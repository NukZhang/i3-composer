package pipeline

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestBacklogCommittedImage(t *testing.T) {
	binary := compileBacklogDockerFixture(t)
	commit := artifacts.DigestOf([]byte("recorded commit"))
	tree := artifacts.DigestOf([]byte("recorded tree"))
	fixture := func(t *testing.T) (*Pipeline, *backlogDockerFake, string) {
		t.Helper()
		p := &Pipeline{Store: artifacts.New(t.TempDir())}
		digest, _, err := p.Store.Put(binary)
		if err != nil {
			t.Fatal(err)
		}
		return p, newBacklogDockerFake(t, binary, http.StatusOK), digest
	}

	t.Run("build proof is reusable and starting uses only the pinned image", func(t *testing.T) {
		p, fake, digest := fixture(t)
		fake.mu.Lock()
		fake.buildStream = []string{
			"Step 1/6 : FROM scratch\n",
			"Authorization: Bearer harmlessFixtureMarker\n",
			"Successfully built\n",
		}
		fake.mu.Unlock()
		got, err := p.BuildBacklogCommittedImage(t.Context(), "build-run", "dev", digest, commit, tree)
		if err != nil || got.ImageRef != fake.imageID || got.ImageDigest != fake.imageID || got.BinaryDigest != digest {
			t.Fatalf("build = %+v, %v", got, err)
		}
		log, err := p.Store.Get(got.LogDigest)
		if err != nil || !bytes.Contains(log, []byte("Step 1/6 : FROM scratch")) ||
			!bytes.Contains(log, []byte("Successfully built")) || bytes.Contains(log, []byte("harmlessFixtureMarker")) ||
			!bytes.Contains(log, []byte("[REDACTED]")) {
			t.Fatalf("stored build log = %q, %v", log, err)
		}
		reopened := &Pipeline{Store: artifacts.New(p.Store.Root())}
		replay, err := reopened.BuildBacklogCommittedImage(t.Context(), "another-run", "test", digest, commit, tree)
		if err != nil || replay != got {
			t.Fatalf("same committed inputs = %+v, %v, want %+v", replay, err, got)
		}
		fake.mu.Lock()
		builds, creates, starts, probes := fake.builds, fake.creates, fake.starts, len(fake.probes)
		runLabel, envLabel := fake.imageLabels[backlogOwnerLabel], fake.imageLabels[backlogEnvLabel]
		fake.mu.Unlock()
		if builds != 1 || creates != 0 || starts != 0 || probes != 0 || runLabel != "" || envLabel != "" {
			t.Fatal("image build used runtime state or run-scoped labels")
		}

		want := BacklogImageRun{ImageDigest: got.ImageDigest, ContainerID: fake.containerID, PreviewURL: fake.preview.URL}
		for range 2 {
			started, err := reopened.StartBacklogCommittedImage(t.Context(), "launch-run", "test", got)
			if err != nil || started != want {
				t.Fatalf("start = %+v, %v, want %+v", started, err, want)
			}
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.builds != 1 || fake.creates != 1 || fake.starts != 1 || len(fake.deletes) != 0 {
			t.Fatalf("Docker mutations: build=%d create=%d start=%d delete=%v", fake.builds, fake.creates, fake.starts, fake.deletes)
		}
		wantOwner := strings.TrimPrefix(artifacts.DigestOf([]byte("test\x00launch-run")), "sha256:")
		if fake.name != "i3-backlog-test-"+wantOwner || fake.labels[backlogOwnerLabel] != wantOwner || fake.labels[backlogEnvLabel] != "test" {
			t.Fatalf("container scope = %q, %v", fake.name, fake.labels)
		}
	})

	t.Run("different commit or tree requires separate genuine evidence", func(t *testing.T) {
		p, fake, digest := fixture(t)
		for i, refs := range [][2]string{{commit, tree}, {tree, tree}, {commit, commit}} {
			fake.mu.Lock()
			fake.imageID = "sha256:" + strings.Repeat(string(rune('a'+i)), 64)
			fake.buildStream = []string{"Build for the current locked input set\n"}
			fake.mu.Unlock()
			got, err := p.BuildBacklogCommittedImage(t.Context(), "run", "dev", digest, refs[0], refs[1])
			if err != nil || got.ImageDigest != fake.imageID {
				t.Fatalf("build %d = %+v, %v", i, got, err)
			}
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.builds != 3 || fake.creates != 0 {
			t.Fatalf("Docker builds=%d creates=%d", fake.builds, fake.creates)
		}
	})

	t.Run("rejects changed launch pins and actual container binary", func(t *testing.T) {
		p, fake, digest := fixture(t)
		got, err := p.BuildBacklogCommittedImage(t.Context(), "run", "dev", digest, commit, tree)
		if err != nil {
			t.Fatal(err)
		}
		unrelated, _, err := p.Store.Put([]byte("stored for a different operation"))
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []store.BacklogBuildArtifact{
			{BinaryDigest: digest, ImageRef: "fixture:latest", ImageDigest: got.ImageDigest, LogDigest: got.LogDigest},
			{BinaryDigest: digest, ImageRef: got.ImageRef, ImageDigest: got.ImageDigest, LogDigest: unrelated},
		} {
			if started, err := p.StartBacklogCommittedImage(t.Context(), "run", "dev", bad); err == nil || started != (BacklogImageRun{}) {
				t.Fatalf("accepted mismatched pin: %+v, %v", started, err)
			}
		}
		fake.mu.Lock()
		fake.archiveBinary = append(bytes.Clone(binary), 0)
		fake.mu.Unlock()
		if started, err := p.StartBacklogCommittedImage(t.Context(), "run", "dev", got); err == nil || started != (BacklogImageRun{}) {
			t.Fatalf("accepted changed binary: %+v, %v", started, err)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.builds != 1 || fake.creates != 1 || fake.starts != 0 || strings.Join(fake.deletes, ",") != "container" {
			t.Fatalf("Docker mutations: build=%d create=%d start=%d delete=%v", fake.builds, fake.creates, fake.starts, fake.deletes)
		}
	})

	t.Run("name collision never takes ownership", func(t *testing.T) {
		p, fake, digest := fixture(t)
		got, err := p.BuildBacklogCommittedImage(t.Context(), "run", "dev", digest, commit, tree)
		if err != nil {
			t.Fatal(err)
		}
		fake.mu.Lock()
		fake.createConflict = true
		fake.mu.Unlock()
		if started, err := p.StartBacklogCommittedImage(t.Context(), "run", "dev", got); err == nil || started != (BacklogImageRun{}) {
			t.Fatalf("accepted name collision: %+v, %v", started, err)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.builds != 1 || fake.creates != 1 || fake.starts != 0 || len(fake.deletes) != 0 {
			t.Fatalf("Docker mutations: build=%d create=%d start=%d delete=%v", fake.builds, fake.creates, fake.starts, fake.deletes)
		}
	})

	t.Run("uncertain create response", func(t *testing.T) {
		truncated := func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "128")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"Id":"`)
		}
		for _, tc := range []struct {
			name         string
			response     func(http.ResponseWriter, *backlogDockerFake)
			wantStarts   int
			wantInspects int
			wantErr      error
			wantStatus   int
		}{
			{
				name: "recovers accepted create with truncated response",
				response: func(w http.ResponseWriter, _ *backlogDockerFake) {
					truncated(w)
				},
				wantStarts: 1, wantInspects: 2,
			},
			{
				name: "preserves create error when name is absent",
				response: func(w http.ResponseWriter, f *backlogDockerFake) {
					f.name = ""
					truncated(w)
				},
				wantInspects: 2, wantErr: io.ErrUnexpectedEOF,
			},
			{
				name: "rejects different run ownership",
				response: func(w http.ResponseWriter, f *backlogDockerFake) {
					delete(f.labels, backlogOwnerLabel)
					truncated(w)
				},
				wantInspects: 2, wantErr: io.ErrUnexpectedEOF,
			},
			{
				name: "checks ambiguous server error",
				response: func(w http.ResponseWriter, _ *backlogDockerFake) {
					w.WriteHeader(http.StatusServiceUnavailable)
				},
				wantStarts: 1, wantInspects: 2,
			},
			{
				name: "returns a definite rejection without readback",
				response: func(w http.ResponseWriter, f *backlogDockerFake) {
					f.name = ""
					w.WriteHeader(http.StatusBadRequest)
				},
				wantInspects: 1, wantStatus: http.StatusBadRequest,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p, fake, digest := fixture(t)
				built, err := p.BuildBacklogCommittedImage(t.Context(), "run", "test", digest, commit, tree)
				if err != nil {
					t.Fatal(err)
				}
				fake.mu.Lock()
				fake.createResponse = tc.response
				fake.mu.Unlock()
				got, err := p.StartBacklogCommittedImage(t.Context(), "run", "test", built)
				if tc.wantStarts > 0 {
					want := BacklogImageRun{ImageDigest: built.ImageDigest, ContainerID: fake.containerID, PreviewURL: fake.preview.URL}
					if err != nil || got != want {
						t.Fatalf("start = %+v, %v, want %+v", got, err, want)
					}
				} else if got != (BacklogImageRun{}) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) ||
					(tc.wantStatus != 0 && !backlogDockerStatus(err, tc.wantStatus)) {
					t.Fatalf("start = %+v, %v, want original create error", got, err)
				}
				fake.mu.Lock()
				defer fake.mu.Unlock()
				if fake.builds != 1 || fake.creates != 1 || fake.starts != tc.wantStarts ||
					fake.nameInspects != tc.wantInspects || len(fake.deletes) != 0 {
					t.Fatalf("Docker calls: build=%d create=%d start=%d inspect by name=%d delete=%v",
						fake.builds, fake.creates, fake.starts, fake.nameInspects, fake.deletes)
				}
			})
		}
	})

	t.Run("bounded decoded log and daemon error after image event", func(t *testing.T) {
		p, fake, digest := fixture(t)
		fake.mu.Lock()
		fake.buildError = true
		fake.buildStream = []string{"temporary daemon output\n"}
		fake.mu.Unlock()
		if got, err := p.BuildBacklogCommittedImage(t.Context(), "run", "test", digest, commit, tree); err == nil || got != (store.BacklogBuildArtifact{}) {
			t.Fatalf("build stream error returned evidence: %+v, %v", got, err)
		}
		fake.mu.Lock()
		fake.buildError = false
		fake.buildStream = []string{
			"FROM scratch\n",
			"https://fixture-user:harmlessURLMarker@example.invalid/build\n",
			strings.Repeat("界", 100_000) + "\n",
		}
		fake.mu.Unlock()
		got, err := p.BuildBacklogCommittedImage(t.Context(), "run", "test", digest, commit, tree)
		if err != nil {
			t.Fatal(err)
		}
		log, err := p.Store.Get(got.LogDigest)
		if err != nil || len(log) == 0 || len(log) > 256<<10 || !utf8.Valid(log) ||
			bytes.Contains(log, []byte("harmlessURLMarker")) || !bytes.Contains(log, []byte("FROM scratch")) {
			t.Fatalf("invalid capped log: bytes=%d, utf8=%t, error=%v", len(log), utf8.Valid(log), err)
		}
	})

	t.Run("upgrading committed image gracefully stops old unit container and reuses volume", func(t *testing.T) {
		p, fake, digest := fixture(t)
		got, err := p.BuildBacklogCommittedImage(t.Context(), "build-run", "test", digest, commit, tree)
		if err != nil {
			t.Fatal(err)
		}
		ctx := wf.WithBacklogDockerScope(t.Context(), "iso/", "unit-billing")
		wantVol := backlogPreviewVolumeName("iso/", "unit-billing", "test")

		v1, err := p.StartBacklogCommittedImage(ctx, "run-v1", "test", got)
		if err != nil {
			t.Fatal(err)
		}
		fake.mu.Lock()
		oldID := v1.ContainerID
		fake.oldContainers = []backlogContainerSummary{{
			ID: oldID, Names: []string{"/" + fake.name},
			Labels: map[string]string{
				backlogManagedLabel: "true", backlogUnitLabel: "unit-billing",
				backlogUnitEnvLabel: "test", backlogLedgerLabel: "iso/",
			},
		}}
		v2ID := strings.Repeat("7", 64)
		fake.containerID = v2ID
		fake.name = ""
		fake.starts = 0
		fake.events = nil
		fake.mu.Unlock()

		v2, err := p.StartBacklogCommittedImage(ctx, "run-v2", "test", got)
		if err != nil {
			t.Fatal(err)
		}
		if v2.ContainerID != v2ID {
			t.Fatalf("v2 container = %q, want %q", v2.ContainerID, v2ID)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.lastMountSource != wantVol || fake.lastMountTarget != "/data" {
			t.Fatalf("expected reused volume %q at /data, got %q at %q", wantVol, fake.lastMountSource, fake.lastMountTarget)
		}
		stopIdx := slices.Index(fake.events, "stop:"+oldID+":t=15")
		delIdx := slices.Index(fake.events, "delete:"+oldID+":force=false")
		createIdx := slices.Index(fake.events, "create:"+v2ID)
		if stopIdx < 0 || delIdx < 0 || createIdx < 0 || !(stopIdx < delIdx && delIdx < createIdx) {
			t.Fatalf("expected graceful stop -> delete -> create order, got %v", fake.events)
		}
		if fake.volumeDeletes != 0 {
			t.Fatalf("volume must never be deleted, got %d", fake.volumeDeletes)
		}
	})
}
