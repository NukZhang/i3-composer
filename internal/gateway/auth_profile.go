package gateway

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const profileID = "ginloop-auth-profile"

func authPlugins(s ReconcileSpec) (object, error) {
	if s.AuthProfile == "keycloak-oidc" {
		if len(s.KeycloakConfig) == 0 {
			return nil, errors.New("P0-06 Keycloak 尚未配置")
		}
		return nil, errors.New("P0-06 Keycloak 尚未接入")
	}
	if s.AuthProfile != "" && s.AuthProfile != Stub {
		return nil, errors.New("不支持的认证模式")
	}
	set := map[string]string{"X-Tenant-Id": "default", "X-User-Id": "stub-dev", "X-User-Roles": "PLATFORM_DEV", "X-Org-Scope": "*", "X-Project-Id": s.ProjectID, "X-Agent-Id": "", "X-Ginloop-Auth-Mode": Stub, "X-Trace-Id": "$request_id"}
	if s.DevContextSwitchEnabled && s.Env != "生产" {
		for k, v := range s.DevContext {
			if !slices.Contains([]string{"X-Tenant-Id", "X-User-Id", "X-User-Roles", "X-Org-Scope"}, k) || !ident.MatchString(v) {
				return nil, errors.New("测试上下文不合法")
			}
			set[k] = v
		}
	}
	// 路由的 proxy-rewrite 会覆盖槽内同名插件，request-id 也会复用来路值。
	// 在更早的 rewrite 阶段清理缓存和请求头，所有路由共用这一个受控函数。
	keys := slices.Sorted(maps.Keys(set))
	var lua strings.Builder
	lua.WriteString("return function(conf, ctx) local put = require('apisix.core').request.set_header\n")
	for _, k := range keys {
		fmt.Fprintf(&lua, "put(ctx, %q, nil)\n", k)
	}
	for _, k := range keys {
		if k == "X-Trace-Id" {
			lua.WriteString("put(ctx, 'X-Trace-Id', ngx.var.request_id)\n")
			continue
		}
		fmt.Fprintf(&lua, "put(ctx, %q, %q)\n", k, set[k])
	}
	var agents []string
	for _, m := range s.Manifests {
		if m.Metadata.AssetKind == "agent" {
			agents = append(agents, m.Metadata.Slug)
		}
	}
	slices.Sort(agents)
	for _, slug := range agents {
		fmt.Fprintf(&lua, "if ngx.var.uri:find(%q, 1, true) == 1 then put(ctx, 'X-Agent-Id', %q) end\n", "/api/v1/"+slug+"/", slug)
	}
	lua.WriteString("end")
	return object{
		"serverless-pre-function": object{"_meta": object{"priority": 13000}, "phase": "rewrite", "functions": []string{lua.String()}},
		"request-id":              object{"header_name": "X-Trace-Id", "include_in_response": true},
		"proxy-rewrite":           object{"headers": object{"remove": keys, "set": set}},
	}, nil
}
