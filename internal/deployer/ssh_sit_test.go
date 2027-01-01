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

func TestSSHDeployRequestValidationAndJSON(t *testing.T) {
	for _, kind := range []string{"go", "jar", "node"} {
		for _, ds := range []string{"", "mysql", "postgres", "redis", "sqlite", "none"} {
			req := SSHDeployRequest{Kind: kind, DataStore: ds}
			if err := req.Validate(); err != nil {
				t.Fatalf("expected valid request (kind=%q dataStore=%q), got err: %v", kind, ds, err)
			}
		}
	}

	for _, badKind := range []string{"", "python", "ruby", "JAR", "nodejs"} {
		req := SSHDeployRequest{Kind: badKind}
		if err := req.Validate(); err == nil {
			t.Fatalf("expected error for invalid kind=%q", badKind)
		}
	}

	for _, badDS := range []string{"mongo", "oracle", "MYSQL", "mariadb"} {
		req := SSHDeployRequest{Kind: "go", DataStore: badDS}
		if err := req.Validate(); err == nil {
			t.Fatalf("expected error for invalid dataStore=%q", badDS)
		}
	}

	// 验证 omitempty 与 *bool=false 的 JSON 序列化契约。
	minimalRaw, err := json.Marshal(SSHDeployRequest{Action: "deploy", Unit: "u1", Commit: "1.0.1", Digest: "sha256:abc", Kind: "go", Env: "SIT"})
	if err != nil {
		t.Fatal(err)
	}
	var minimalMap map[string]any
	if err := json.Unmarshal(minimalRaw, &minimalMap); err != nil {
		t.Fatal(err)
	}
	if _, hasDS := minimalMap["dataStore"]; hasDS {
		t.Fatalf("empty dataStore should be omitted: %s", minimalRaw)
	}
	if _, hasDapr := minimalMap["dapr"]; hasDapr {
		t.Fatalf("nil dapr should be omitted: %s", minimalRaw)
	}

	daprFalse := false
	explicitRaw, err := json.Marshal(SSHDeployRequest{
		Action: "deploy", Unit: "u1", Commit: "1.0.1", Digest: "sha256:abc",
		Kind: "node", Env: "SIT", DataStore: "none", Dapr: &daprFalse,
	})
	if err != nil {
		t.Fatal(err)
	}
	var explicitMap map[string]any
	if err := json.Unmarshal(explicitRaw, &explicitMap); err != nil {
		t.Fatal(err)
	}
	if explicitMap["dataStore"] != "none" {
		t.Fatalf("expected dataStore=none, got %v", explicitMap["dataStore"])
	}
	if v, ok := explicitMap["dapr"].(bool); !ok || v {
		t.Fatalf("expected dapr=false, got %v (present=%v)", explicitMap["dapr"], ok)
	}
}

func TestRealSSHSITClientDeployNodeDataStoreDaprAndRejections(t *testing.T) {
	calls := 0
	var lastHeader map[string]any
	var lastPayload []byte

	addr, keyPath, khPath := startMockSSHReceiver(t, func(header map[string]any, payload []byte) (string, string, uint32) {
		calls++
		lastHeader = header
		lastPayload = append([]byte(nil), payload...)
		return `{"ok":true,"imageDigest":"sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","url":"http://58.87.67.254:18082/app/pbc-ts/","container":"i3-sit-pbc-ts"}` + "\n", "", 0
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

	daprTrue := true
	nodeZip := []byte("PK\x03\x04node-zip-v1-bytes")
	res, err := client.Deploy(context.Background(), SSHDeployRequest{
		Unit:      "pbc-ts",
		Commit:    "1.0.1",
		Digest:    "sha256:9999",
		Kind:      "node",
		Env:       "SIT",
		DataStore: "postgres",
		Dapr:      &daprTrue,
	}, nodeZip)
	if err != nil || !res.OK {
		t.Fatalf("node Deploy failed: res=%+v err=%v", res, err)
	}
	if lastHeader["kind"] != "node" || lastHeader["dataStore"] != "postgres" || lastHeader["dapr"] != true || !bytes.Equal(lastPayload, nodeZip) {
		t.Fatalf("unexpected node wire header/payload: header=%v len=%d", lastHeader, len(lastPayload))
	}

	daprFalse := false
	if _, err := client.Deploy(context.Background(), SSHDeployRequest{
		Unit:      "pbc-go",
		Commit:    "1.0.1",
		Digest:    "sha256:8888",
		Kind:      "go",
		Env:       "SIT",
		DataStore: "none",
		Dapr:      &daprFalse,
	}, []byte("elf")); err != nil {
		t.Fatalf("go Deploy with dapr=false failed: %v", err)
	}
	if lastHeader["kind"] != "go" || lastHeader["dataStore"] != "none" || lastHeader["dapr"] != false {
		t.Fatalf("unexpected go wire header: %v", lastHeader)
	}

	beforeReject := calls
	if _, err := client.Deploy(context.Background(), SSHDeployRequest{
		Unit: "pbc-bad", Commit: "1.0.1", Digest: "sha256:0", Kind: "python", Env: "SIT",
	}, []byte("py")); err == nil {
		t.Fatal("expected unsupported kind to be rejected")
	}
	if _, err := client.Deploy(context.Background(), SSHDeployRequest{
		Unit: "pbc-bad", Commit: "1.0.1", Digest: "sha256:0", Kind: "go", Env: "SIT", DataStore: "oracle",
	}, []byte("go")); err == nil {
		t.Fatal("expected unsupported dataStore to be rejected")
	}
	if calls != beforeReject {
		t.Fatalf("invalid requests must fail locally before dialing SSH, got %d extra calls", calls-beforeReject)
	}
}

func TestSSHDeployRequestValidateExtraEnv(t *testing.T) {
	r := SSHDeployRequest{Kind: "jar", ExtraEnv: map[string]string{
		"EMQX_BROKER_URL": "mqtt://broker", "TSDB_DSN": "db", "MINIO_BUCKET": "bucket",
	}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"LD_PRELOAD": "lib", "LD_LIBRARY_PATH": "lib", "PATH": "bin",
		"JAVA_TOOL_OPTIONS": "options", "BASH_ENV": "rc", "PG_HOST": "db\nPATH=test",
	} {
		r.ExtraEnv = map[string]string{key: value}
		if err := r.Validate(); err == nil {
			t.Error(key)
		}
	}
}
