package pipeline

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPurgeUnitDirsRemovesWorkAndSpecDataOnlyForTarget(t *testing.T) {
	artDir := filepath.Join(t.TempDir(), "artifacts")
	workDir := filepath.Join(t.TempDir(), "work")
	p := &Pipeline{
		Store: artifacts.New(artDir),
		Work:  workDir,
	}

	targetWork := filepath.Join(workDir, "u-del", "1.0.1")
	keepWork := filepath.Join(workDir, "u-keep", "1.0.1")
	if err := os.MkdirAll(targetWork, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(keepWork, 0o755); err != nil {
		t.Fatal(err)
	}
	targetSpecTest, err := p.specDataDir("u-del", "test")
	if err != nil {
		t.Fatal(err)
	}
	targetSpecCustom, err := p.specDataDir("u-del", "staging-1")
	if err != nil {
		t.Fatal(err)
	}
	keepSpecTest, err := p.specDataDir("u-keep", "test")
	if err != nil {
		t.Fatal(err)
	}

	removed, err := p.PurgeUnitDirs("u-del", []string{"staging-1"})
	if err != nil {
		t.Fatalf("PurgeUnitDirs failed: %v", err)
	}
	if removed != 3 {
		t.Fatalf("expected 3 dirs removed (work + test + staging-1), got %d", removed)
	}
	for _, gone := range []string{filepath.Join(workDir, "u-del"), targetSpecTest, targetSpecCustom} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted", gone)
		}
	}
	for _, alive := range []string{keepWork, keepSpecTest} {
		if _, err := os.Stat(alive); err != nil {
			t.Fatalf("unrelated dir %s must remain intact: %v", alive, err)
		}
	}
}

func TestPurgeUnitDockerResourcesRespectsLedgerAndDeletesNamedVolumes(t *testing.T) {
	var (
		mu             sync.Mutex
		stoppedIDs     []string
		deletedContIDs []string
		deletedImgs    []string
		deletedVols    []string
	)
	cidTarget := strings.Repeat("a", 64)
	cidOtherLedger := strings.Repeat("b", 64)
	imgManaged := "sha256:" + strings.Repeat("c", 64)
	volTest := backlogPreviewVolumeName("pref/", "u-del", "test")
	volDev := backlogPreviewVolumeName("pref/", "u-del", "dev")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]dockerContainerDetailSummary{
				{
					ID:      cidTarget,
					Names:   []string{"/i3-backlog-test-1"},
					ImageID: imgManaged,
					State:   "running",
					Labels: map[string]string{
						backlogManagedLabel: "true",
						backlogUnitLabel:    "u-del",
						backlogUnitEnvLabel: "test",
						backlogLedgerLabel:  "pref/",
					},
				},
				{
					ID:      cidOtherLedger,
					Names:   []string{"/i3-backlog-test-other"},
					ImageID: imgManaged,
					State:   "running",
					Labels: map[string]string{
						backlogManagedLabel: "true",
						backlogUnitLabel:    "u-del",
						backlogUnitEnvLabel: "test",
						backlogLedgerLabel:  "other-pref/",
					},
				},
			})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/containers/") && strings.HasSuffix(r.URL.Path, "/stop"):
			stoppedIDs = append(stoppedIDs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/"):
			deletedContIDs = append(deletedContIDs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Config": map[string]any{
					"Labels": map[string]string{
						backlogManagedLabel: "true",
						backlogUnitLabel:    "u-del",
						backlogLedgerLabel:  "pref/",
					},
				},
			})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/images/"):
			deletedImgs = append(deletedImgs, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Volumes": []map[string]any{
					{"Name": volTest, "Labels": map[string]string{backlogManagedLabel: "true", backlogUnitLabel: "u-del", backlogLedgerLabel: "pref/"}},
				},
			})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/volumes/"):
			name := strings.TrimPrefix(r.URL.Path, backlogDockerAPI+"/volumes/")
			if name == volTest || name == volDev {
				deletedVols = append(deletedVols, name)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	engine := backlogEngine{client: &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			srv.Config.Handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}}
	res, err := purgeUnitDockerResourcesWithEngine(t.Context(), engine, "pref/", "u-del", nil)
	if err != nil {
		t.Fatalf("purgeUnitDockerResourcesWithEngine failed: %v", err)
	}
	if len(res.RemovedContainers) != 1 || res.RemovedContainers[0] != "i3-backlog-test-1" {
		t.Fatalf("must remove only matching ledger container, got %+v", res.RemovedContainers)
	}
	if len(res.RemovedImages) != 1 {
		t.Fatalf("expected managed image removed, got %+v", res.RemovedImages)
	}
	if len(res.RemovedVolumes) != 2 {
		t.Fatalf("expected test & dev named volumes removed, got %+v", res.RemovedVolumes)
	}
	if len(stoppedIDs) != 1 || len(deletedContIDs) != 1 || len(deletedImgs) != 1 || len(deletedVols) != 2 {
		t.Fatalf("unexpected docker API call counts: stop=%d delC=%d delImg=%d delVol=%d",
			len(stoppedIDs), len(deletedContIDs), len(deletedImgs), len(deletedVols))
	}
}
