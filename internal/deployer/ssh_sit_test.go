package deployer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func generateED25519KeyFiles(t *testing.T, dir, name string) (string, ssh.Signer, ssh.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, name)
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return keyPath, signer, sshPub
}

func startMockSSHReceiver(t *testing.T, handler func(header map[string]any, payload []byte) (string, string, uint32)) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	_, hostSigner, hostPub := generateED25519KeyFiles(t, dir, "host_ed25519")
	clientKeyPath, _, clientPub := generateED25519KeyFiles(t, dir, "client_ed25519")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	khPath := filepath.Join(dir, "known_hosts")
	khLine := knownhosts.Line([]string{ln.Addr().String()}, hostPub) + "\n"
	if err := os.WriteFile(khPath, []byte(khLine), 0o600); err != nil {
		t.Fatal(err)
	}

	serverCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("unauthorized key")
		},
	}
	serverCfg.AddHostKey(hostSigner)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, chans, reqs, err := ssh.NewServerConn(c, serverCfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range chReqs {
							if req.Type == "exec" {
								_ = req.Reply(true, nil)
								br := bufio.NewReader(ch)
								line, _ := br.ReadBytes('\n')
								payload, _ := io.ReadAll(br)
								var header map[string]any
								_ = json.Unmarshal(bytes.TrimSpace(line), &header)
								out, errOut, code := handler(header, payload)
								if out != "" {
									_, _ = io.WriteString(ch, out)
								}
								if errOut != "" {
									_, _ = io.WriteString(ch.Stderr(), errOut)
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{Status: code}))
								return
							}
							_ = req.Reply(false, nil)
						}
					}()
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), clientKeyPath, khPath
}

func TestRealSSHSITClientDeployRollbackStop(t *testing.T) {
	var gotAction, gotKind string
	var gotPayload []byte

	addr, keyPath, khPath := startMockSSHReceiver(t, func(header map[string]any, payload []byte) (string, string, uint32) {
		gotAction, _ = header["action"].(string)
		gotKind, _ = header["kind"].(string)
		gotPayload = append([]byte(nil), payload...)
		switch gotAction {
		case "deploy":
			return `{"ok":true,"imageDigest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","url":"http://58.87.67.254:18082","container":"i3-sit-app"}` + "\n", "", 0
		case "rollback":
			return `{"ok":true,"imageDigest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","url":"http://58.87.67.254:18082","container":"i3-sit-app"}` + "\n", "", 0
		case "stop":
			return `{"ok":true,"container":"i3-sit-app"}` + "\n", "", 0
		default:
			return "", "unknown action\n", 1
		}
	})

	client, err := NewSSHSITClient(SSHSITConfig{
		Host:           addr,
		User:           "i3-sit-app",
		KeyFile:        keyPath,
		KnownHostsFile: khPath,
		PublicURL:      "http://58.87.67.254:18082",
	})
	if err != nil {
		t.Fatalf("NewSSHSITClient failed: %v", err)
	}

	fakeJar := []byte("PK\x03\x04fake-spring-boot-jar-bytes")
	res, err := client.Deploy(context.Background(), SSHDeployRequest{
		Unit:   "pbc-demo",
		Commit: "1.0.8",
		Digest: "sha256:1234",
		Kind:   "jar",
		Env:    "SIT",
	}, fakeJar)
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if gotAction != "deploy" || gotKind != "jar" || !bytes.Equal(gotPayload, fakeJar) {
		t.Fatalf("unexpected wire payload: action=%q kind=%q len=%d", gotAction, gotKind, len(gotPayload))
	}
	if !res.OK || res.URL != "http://58.87.67.254:18082" {
		t.Fatalf("unexpected deploy result: %+v", res)
	}

	rbRes, err := client.Rollback(context.Background(), SSHRollbackRequest{
		Unit:        "pbc-demo",
		Commit:      "1.0.7",
		ImageDigest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Env:         "SIT",
	})
	if err != nil || !rbRes.OK || gotAction != "rollback" {
		t.Fatalf("Rollback failed: res=%+v err=%v", rbRes, err)
	}

	if err := client.Stop(context.Background(), "pbc-demo"); err != nil || gotAction != "stop" {
		t.Fatalf("Stop failed: err=%v action=%q", err, gotAction)
	}
}
