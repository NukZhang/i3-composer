package codegen

import (
	"fmt"
	"slices"
	"strings"
)

const legacyJavaPrefix = javaSourceDir + "com/gzw/supervision/"
const legacyJavaMigration = javaMigrationDir + "V001__init_schema.sql"

// IsLegacyJavaTemplate identifies a historical generator output by content.
// Paths alone cannot distinguish a customer's investment module from the sample.
func IsLegacyJavaTemplate(files map[string]string) bool {
	if files["backend/pom.xml"] != javaVuePOM {
		return false
	}
	for _, file := range legacyJavaVueFiles(Spec{}) {
		if file.Path == legacyJavaMigration && files[file.Path] != file.Content {
			return false
		}
		if file.Path == legacyJavaPrefix+"invest/InvestRepository.java" {
			return files[file.Path] == file.Content
		}
	}
	return false
}

func migrateJavaStoryTemplate(root string, base JavaStoryBase, auth javaListAuth) (map[string]string, []string, string, error) {
	files := cloneJavaFiles(base.Files)
	origin := base.LegacyOrigin
	var retained []string
	var sample []string
	for _, template := range legacyJavaVueFiles(Spec{}) {
		name := template.Path
		if strings.HasPrefix(name, legacyJavaPrefix+"invest/") || strings.HasPrefix(name, legacyJavaPrefix+"runtime/") ||
			name == "backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java" {
			sample = append(sample, name)
		}
	}
	protectSample := base.LegacyDeployed
	for name, content := range files {
		if slices.Contains(sample, name) {
			protectSample = protectSample || content != origin[name]
			continue
		}
		if strings.HasPrefix(name, legacyJavaPrefix+"invest/") || strings.HasPrefix(name, legacyJavaPrefix+"runtime/") ||
			(strings.HasSuffix(name, ".java") && (strings.Contains(content, javaBaseRoot+".invest") || strings.Contains(content, javaBaseRoot+".runtime"))) {
			protectSample = true
		}
	}
	for _, name := range sample {
		if files[name] == "" {
			continue
		}
		if protectSample {
			retained = append(retained, name)
		} else {
			delete(files, name)
		}
	}

	// 已有应用的启动扫描及手写类保留原包。仅在整个 Java 源码仍为模板时迁移根包。
	for name, content := range files {
		if strings.HasSuffix(name, ".java") && origin[name] != content && !ownedJavaStoryFile(files, name, content) {
			root = javaBaseRoot
			retained = append(retained, name)
		}
	}
	if protectSample || base.LegacyDeployed {
		root = javaBaseRoot
	}
	neutral, err := javaNeutralFiles(root)
	if err != nil {
		return nil, retained, root, err
	}
	preserveFront := protectSample
	for _, name := range []string{"frontend/index.html", "frontend/src/main.ts", "frontend/src/App.vue"} {
		if files[name] != origin[name] && files[name] != neutral[name] {
			preserveFront = true
			retained = append(retained, name)
		}
	}
	if preserveFront {
		if err := addJavaStoryEntry(files, neutral, origin, auth.Signed()); err != nil {
			return nil, retained, root, err
		}
	}
	for name, content := range neutral {
		if name == javaMigrationDir+"V001__principal.sql" {
			continue
		}
		if preserveFront && strings.HasPrefix(name, "frontend/") {
			continue
		}
		if old, exists := files[name]; exists && old != origin[name] && old != content {
			retained = append(retained, name)
			continue
		}
		// 同一根包内保留已有入口，以免已有组件未被扫描到。
		if root == javaBaseRoot && (name == legacyJavaPrefix+"Application.java" || name == legacyJavaPrefix+"HealthController.java" || name == javaResourceDir+"application.yml" || name == "backend/pom.xml") {
			continue
		}
		if protectSample && strings.HasPrefix(name, legacyJavaPrefix+"common/") && files[name] != "" {
			continue
		}
		files[name] = content
	}
	if root != javaBaseRoot {
		delete(files, legacyJavaPrefix+"SupervisionApplication.java")
		delete(files, legacyJavaPrefix+"HealthController.java")
		delete(files, legacyJavaPrefix+"common/SchemaMigrationRunner.java")
		delete(files, legacyJavaPrefix+"common/DecimalJsonConfig.java")
	}
	// 无论本轮是否清理示例业务，历史 V001 的文件名及字节都用于迁移核对。
	if files[legacyJavaMigration] != "" {
		retained = append(retained, legacyJavaMigration)
	}
	principal, err := javaNextMigration(files, "principal")
	if err != nil {
		return nil, retained, root, err
	}
	if _, ok := files[principal]; !ok {
		files[principal] = neutral[javaMigrationDir+"V001__principal.sql"]
	}
	slices.Sort(retained)
	return files, slices.Compact(retained), root, nil
}

func addJavaStoryEntry(files, neutral, origin map[string]string, signed bool) error {
	const vite = "frontend/vite.config.js"
	previous := files[vite]
	if origin[vite] != javaVueViteConfig {
		return fmt.Errorf("无法核对旧前端的 Vite 入口，保留现有构建配置")
	}
	config := strings.Replace(javaVueViteConfig, "base: './',", "base: './',\n  build: { rollupOptions: { input: ['index.html', 'stories/index.html'] } },", 1)
	if previous != origin[vite] && previous != config {
		return fmt.Errorf("保留已修改的 Vite 构建配置，请确认业务清单的增量入口")
	}
	for name, content := range javaStoryEntry(neutral) {
		if current := files[name]; current != "" && current != content {
			if signed && strings.HasSuffix(name, "/App.vue") && ownedJavaStoryFile(files, name, current) {
				continue
			}
			return fmt.Errorf("保留已修改的清单附加入口 %s", name)
		}
		files[name] = content
	}
	files[vite] = config
	return nil
}

func javaStoryEntry(neutral map[string]string) map[string]string {
	return map[string]string{
		"frontend/stories/index.html":   strings.Replace(neutral["frontend/index.html"], "/src/main.ts", "/src/i3-story/main.ts", 1),
		"frontend/src/i3-story/main.ts": neutral["frontend/src/main.ts"],
		"frontend/src/i3-story/App.vue": strings.Replace(neutral["frontend/src/App.vue"], "'./stories/*.json'", "'../stories/*.json'", 1),
	}
}
