package store

import (
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type DepWhitelistEntry struct {
	ID         string `json:"id"`
	Ecosystem  string `json:"ecosystem"`
	Coord      string `json:"coord"`
	Version    string `json:"version"`
	License    string `json:"license"`
	Reason     string `json:"reason"`
	SHA256     string `json:"sha256"`
	Status     string `json:"status"`
	CacheReady bool   `json:"cacheReady"`
}

func (e DepWhitelistEntry) Dependency() domain.Dependency {
	return domain.Dependency{Ecosystem: e.Ecosystem, Coord: e.Coord, Version: e.Version}
}
func (e DepWhitelistEntry) Valid() bool {
	return e.Dependency().Valid() && strings.TrimSpace(e.License) != "" && strings.TrimSpace(e.Reason) != ""
}

type DepWhitelistView map[string]DepWhitelistEntry

func (v DepWhitelistView) Ready(d domain.Dependency) bool {
	return v.CacheDigest(d) != ""
}

func (v DepWhitelistView) CacheDigest(d domain.Dependency) string {
	for _, e := range v {
		if e.Dependency() == d && e.Status == "approved" && e.CacheReady {
			return e.SHA256
		}
	}
	return ""
}
func ProjectDepWhitelist(facts []Fact) DepWhitelistView {
	v := DepWhitelistView{}
	active := map[domain.Dependency]bool{}
	for _, f := range facts {
		if !strings.HasPrefix(f.Type, "ops.dep_whitelist.") {
			continue
		}
		var x DepWhitelistEntry
		if json.Unmarshal(f.Payload, &x) != nil || x.ID == "" {
			continue
		}
		e, exists := v[x.ID]
		switch f.Type {
		case FactDepWhitelistProposed:
			if exists || !x.Valid() || active[x.Dependency()] {
				continue
			}
			active[x.Dependency()] = true
			e = x
			e.Status = "proposed"
			e.CacheReady = false
			e.SHA256 = ""
		case FactDepWhitelistApproved:
			if e.Status != "proposed" {
				continue
			}
			e.Status = "approved"
		case FactDepWhitelistRevoked:
			if !exists || e.Status == "revoked" {
				continue
			}
			delete(active, e.Dependency())
			e.Status = "revoked"
			e.CacheReady = false
		case FactDepCacheSynced:
			if _, err := hex.DecodeString(x.SHA256); err != nil || len(x.SHA256) != 64 || e.Status != "approved" || e.CacheReady && e.SHA256 != x.SHA256 {
				continue
			}
			e.CacheReady = true
			e.SHA256 = x.SHA256
		default:
			continue
		}
		v[x.ID] = e
	}
	return v
}
