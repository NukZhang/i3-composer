package domain

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
)

type Dependency struct{ Ecosystem, Coord, Version string }
type DepAllowed func(Dependency) bool

var (
	mavenName     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*:[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	npmName       = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
	lockedVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+([.-][A-Za-z0-9]+)*$`)
	wildcard      = regexp.MustCompile(`(^|[.-])X($|[.-])`)
	npmVersion    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$`)
	errManifest   = errors.New("构建清单只允许追加已审批且精确锁定版本的依赖")
)

func (d Dependency) Valid() bool {
	v := strings.ToUpper(d.Version)
	if strings.Contains(v, "SNAPSHOT") || strings.Contains(v, "LATEST") || strings.Contains(d.Coord, "..") || wildcard.MatchString(v) || !lockedVersion.MatchString(v) {
		return false
	}
	return d.Ecosystem == "maven" && mavenName.MatchString(d.Coord) && !strings.Contains(d.Coord, ".:") || d.Ecosystem == "npm" && npmName.MatchString(d.Coord) && npmVersion.MatchString(v)
}

// XML 只剥离 project/dependencies 下的直接声明，父 POM、插件、属性及其他节点均参与原样比较。
type pomDep struct {
	Group    string `xml:"groupId"`
	Artifact string `xml:"artifactId"`
	Version  string `xml:"version"`
	Raw      string `xml:",innerxml"`
}

var plainDep = regexp.MustCompile(`^\s*<groupId>[^<]+</groupId>\s*<artifactId>[^<]+</artifactId>\s*<version>[^<]+</version>\s*$`)

func splitPom(src string) (string, []pomDep, error) {
	dec := xml.NewDecoder(strings.NewReader(src))
	var deps []pomDep
	var stack []string
	var rest strings.Builder
	seen, root := false, false
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err == io.EOF && root && len(stack) == 0 {
			return rest.String(), deps, nil
		}
		if err != nil {
			return "", nil, errManifest
		}
		switch t := tok.(type) {
		case xml.Directive:
			return "", nil, errManifest
		case xml.StartElement:
			if len(stack) == 0 {
				if root || t.Name.Local != "project" {
					return "", nil, errManifest
				}
				root = true
			}
			// 业务脚手架不使用 profile、插件依赖或 dependencyManagement，避免旁路新增声明。
			if len(stack) != 1 && t.Name.Local == "dependencies" {
				return "", nil, errManifest
			}
			if len(stack) == 1 && t.Name.Local == "dependencies" {
				if seen {
					return "", nil, errManifest
				}
				seen = true
			}
			if len(stack) == 2 && stack[1] == "dependencies" && t.Name.Local == "dependency" {
				var d pomDep
				if len(t.Attr) > 0 || src[start:dec.InputOffset()] != "<dependency>" || dec.DecodeElement(&d, &t) != nil {
					return "", nil, errManifest
				}
				deps = append(deps, d)
				continue
			}
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if strings.TrimSpace(string(t)) == "" {
				continue
			}
		}
		rest.WriteString(src[start:dec.InputOffset()])
	}
}

func ValidatePomWhitelistDiff(before, after string, allow DepAllowed) error {
	a, old, e := splitPom(before)
	if e != nil {
		return e
	}
	b, next, e := splitPom(after)
	if e != nil || a != b || len(next) < len(old) {
		return errManifest
	}
	seen := map[string]bool{}
	for i, x := range next {
		d := Dependency{"maven", x.Group + ":" + x.Artifact, x.Version}
		if seen[d.Coord] {
			return errManifest
		}
		seen[d.Coord] = true
		if i < len(old) {
			if old[i] != x {
				return errManifest
			}
			continue
		}
		if !plainDep.MatchString(x.Raw) || !d.Valid() || allow == nil || !allow(d) {
			return errManifest
		}
	}
	return nil
}

func splitPackage(src string) (map[string]any, map[string]string, error) {
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	obj := map[string]any{}
	deps := map[string]string{}
	tok, e := dec.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, nil, errManifest
	}
	for dec.More() {
		key, e := dec.Token()
		if e != nil {
			return nil, nil, errManifest
		}
		k := key.(string)
		if _, ok := obj[k]; ok {
			return nil, nil, errManifest
		}
		if k == "dependencies" {
			tok, e = dec.Token()
			if e != nil || tok != json.Delim('{') {
				return nil, nil, errManifest
			}
			for dec.More() {
				name, e := dec.Token()
				if e != nil {
					return nil, nil, errManifest
				}
				var version string
				if _, ok := deps[name.(string)]; ok || dec.Decode(&version) != nil || version == "" {
					return nil, nil, errManifest
				}
				deps[name.(string)] = version
			}
			if _, e = dec.Token(); e != nil {
				return nil, nil, errManifest
			}
			obj[k] = nil
		} else {
			var v any
			if dec.Decode(&v) != nil {
				return nil, nil, errManifest
			}
			obj[k] = v
		}
	}
	if _, e = dec.Token(); e != nil || dec.Decode(new(any)) != io.EOF {
		return nil, nil, errManifest
	}
	delete(obj, "dependencies")
	return obj, deps, nil
}
func ValidatePackageJSONWhitelistDiff(before, after string, allow DepAllowed) error {
	a, old, e := splitPackage(before)
	if e != nil {
		return e
	}
	b, next, e := splitPackage(after)
	if e != nil || !reflect.DeepEqual(a, b) {
		return errManifest
	}
	for k, v := range old {
		if next[k] != v {
			return errManifest
		}
	}
	for k, v := range next {
		d := Dependency{"npm", k, v}
		if old[k] == "" && (!d.Valid() || allow == nil || !allow(d)) {
			return errManifest
		}
	}
	return nil
}

// 构建没有补丁上下文，只豁免平台两套脚手架的固定直接依赖。
func CheckBuildDependencies(eco, src string, allow DepAllowed) error {
	if allow == nil {
		allow = func(Dependency) bool { return false }
	}
	if eco == "npm" {
		obj, deps, e := splitPackage(src)
		if e != nil {
			return e
		}
		for _, key := range []string{"optionalDependencies", "peerDependencies", "overrides"} {
			if _, ok := obj[key]; ok {
				return errManifest
			}
		}
		if dev, ok := obj["devDependencies"]; ok {
			m, ok := dev.(map[string]any)
			if !ok {
				return errManifest
			}
			for k, v := range m {
				if expected := map[string]string{"vite": "6.0.7", "typescript": "5.9.3", "@vitejs/plugin-vue": "5.2.1"}[k]; expected == "" || v != expected {
					return errManifest
				}
			}
		}
		for k, v := range deps {
			if k == "vue" && v == "3.5.13" {
				continue
			}
			d := Dependency{eco, k, v}
			if !d.Valid() || !allow(d) {
				return errManifest
			}
		}
		return nil
	}
	_, deps, e := splitPom(src)
	if e != nil {
		return e
	}
	for _, x := range deps {
		d := Dependency{eco, x.Group + ":" + x.Artifact, x.Version}
		switch d.Coord {
		case "org.springframework.boot:spring-boot-starter-web", "org.springframework.boot:spring-boot-starter-jdbc", "org.springframework.boot:spring-boot-starter-validation", "org.springframework.boot:spring-boot-starter-actuator", "org.springframework.boot:spring-boot-starter-test", "com.h2database:h2", "com.mysql:mysql-connector-j", "org.postgresql:postgresql", "org.flywaydb:flyway-core", "org.flywaydb:flyway-mysql", "org.flywaydb:flyway-database-postgresql":
			if d.Version == "" {
				continue
			}
		case "org.xerial:sqlite-jdbc":
			if d.Version == "3.47.1.0" {
				continue
			}
		case "com.baomidou:mybatis-plus-spring-boot3-starter":
			if d.Version == "3.5.7" {
				continue
			}
		case "com.tngtech.archunit:archunit":
			if d.Version == "1.3.0" {
				continue
			}
		}
		if !plainDep.MatchString(x.Raw) || !d.Valid() || !allow(d) {
			return errManifest
		}
	}
	return nil
}
