package store

import "encoding/json"

// 控制面只保留事件 ID 摘要，业务正文、扩展属性和连接参数均不进入项目账本。
type MeshAudit struct {
	ProjectID       string `json:"projectId"`
	Env             string `json:"env,omitempty"`
	Topic           string `json:"topic,omitempty"`
	DeadLetterTopic string `json:"deadLetterTopic,omitempty"`
	EventIDHash     string `json:"eventIdHash,omitempty"`
}

type MeshView struct {
	Reconciled map[string]MeshAudit `json:"reconciled"`
	Replays    []MeshAudit          `json:"replays"`
}

func ProjectMesh(project string, facts []Fact) (MeshView, error) {
	v := MeshView{map[string]MeshAudit{}, []MeshAudit{}}
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return v, err
			}
			if p.ID == project {
				v = MeshView{map[string]MeshAudit{}, []MeshAudit{}}
			}
			continue
		}
		if f.Type != FactMeshReconciled && f.Type != FactMeshDLQReplayed {
			continue
		}
		var a MeshAudit
		if err := json.Unmarshal(f.Payload, &a); err != nil {
			return v, err
		}
		if a.ProjectID != project {
			continue
		}
		if f.Type == FactMeshReconciled {
			v.Reconciled[a.Env] = a
		} else {
			v.Replays = append(v.Replays, a)
		}
	}
	return v, nil
}
