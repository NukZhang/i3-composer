package codegen

import (
	"fmt"
	"regexp"
	"strings"
)

var javaWordPattern = regexp.MustCompile(`\bjava\b`)

// IsJavaVueStack 判断单元 AD 架构正文是否声明了 Java / Spring Boot 技术栈（#IL1PPO）。
func IsJavaVueStack(adText string) bool {
	lower := strings.ToLower(strings.TrimSpace(adText))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "spring boot") ||
		strings.Contains(lower, "springboot") ||
		javaWordPattern.MatchString(lower)
}

func javaStringLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", "")
	return `"` + r.Replace(strings.TrimSpace(s)) + `"`
}

// JavaVueFiles 按 AD 架构生成可离线编译、测试、打包并启动预览的 Vue 3 + Java Spring Boot 3 全栈工程（#IL1PPO）。
func JavaVueFiles(s Spec) []File {
	unitID := s.UnitID
	if unitID == "" {
		unitID = "supervision"
	}
	unitName := s.UnitName
	if unitName == "" {
		unitName = unitID
	}
	title := s.Title
	if title == "" {
		title = unitName
	}

	pomXML := `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>3.3.5</version>
    <relativePath/>
  </parent>

  <groupId>com.gzw</groupId>
  <artifactId>supervision-service</artifactId>
  <version>0.1.0</version>
  <name>supervision-service</name>

  <properties>
    <java.version>21</java.version>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>

  <dependencies>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-web</artifactId>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-actuator</artifactId>
    </dependency>
    <dependency>
      <groupId>com.h2database</groupId>
      <artifactId>h2</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-test</artifactId>
      <scope>test</scope>
    </dependency>
  </dependencies>

  <build>
    <plugins>
      <plugin>
        <groupId>org.springframework.boot</groupId>
        <artifactId>spring-boot-maven-plugin</artifactId>
      </plugin>
    </plugins>
  </build>
</project>
`

	appYML := `server:
  address: 127.0.0.1
  port: 8080

spring:
  application:
    name: supervision-service

management:
  endpoints:
    web:
      exposure:
        include: health,info
`

	appJava := `package com.gzw.supervision;

import java.util.HashMap;
import java.util.Map;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.web.context.WebServerInitializedEvent;
import org.springframework.context.ApplicationListener;

@SpringBootApplication
public class SupervisionApplication {
  public static void main(String[] args) {
    SpringApplication app = new SpringApplication(SupervisionApplication.class);
    String addr = System.getenv("ADDR");
    String host = "127.0.0.1";
    int port = 8080;
    if (addr != null && !addr.isBlank()) {
      int idx = addr.lastIndexOf(':');
      if (idx > 0) {
        host = addr.substring(0, idx);
        port = Integer.parseInt(addr.substring(idx + 1));
      } else {
        port = Integer.parseInt(addr.trim());
      }
    }
    Map<String, Object> props = new HashMap<>();
    props.put("server.address", host);
    props.put("server.port", port);
    app.setDefaultProperties(props);

    final String listenHost = host;
    app.addListeners((ApplicationListener<WebServerInitializedEvent>) event -> {
      System.err.println("listen=" + listenHost + ":" + event.getWebServer().getPort());
    });
    app.run(args);
  }
}
`

	healthJava := fmt.Sprintf(`package com.gzw.supervision;

import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class HealthController {
  @GetMapping("/healthz")
  public Map<String, Object> healthz() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("ok", true);
    res.put("unit", %s);
    res.put("stack", "Vue 3 + Java Spring Boot 3");
    return res;
  }

  @GetMapping("/api/v1/meta")
  public Map<String, Object> meta() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("unit", %s);
    res.put("unitName", %s);
    res.put("title", %s);
    res.put("stack", "Vue 3 + Java Spring Boot 3");
    res.put("acceptCount", %d);
    return res;
  }
}
`, javaStringLiteral(unitID), javaStringLiteral(unitID), javaStringLiteral(unitName), javaStringLiteral(title), len(s.Accept))

	investJava := `package com.gzw.supervision.invest;

import java.math.BigDecimal;
import java.math.RoundingMode;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicLong;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/v1/invest")
public class InvestController {
  private final AtomicLong seq = new AtomicLong(1);
  private final List<Map<String, Object>> records = new CopyOnWriteArrayList<>();
  private final Map<String, Map<String, Object>> idempotent = new ConcurrentHashMap<>();

  @GetMapping("/forms")
  public Map<String, Object> listForms() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("items", new ArrayList<>(records));
    res.put("total", records.size());
    return res;
  }

  @PostMapping("/forms")
  public ResponseEntity<Map<String, Object>> createForm(@RequestBody Map<String, Object> body) {
    if (body == null) {
      return ResponseEntity.badRequest().body(Map.of("error", "请求体不能为空"));
    }
    String formType = stringVal(body.get("formType"));
    String fundCode = stringVal(body.get("fundCode"));
    String amountRaw = stringVal(body.get("amount"));
    String idemKey = stringVal(body.get("idempotencyKey"));
    if (fundCode.isEmpty()) {
      return ResponseEntity.badRequest().body(Map.of("error", "fundCode 不能为空"));
    }
    if (formType.isEmpty()) {
      formType = "FG-01";
    }
    BigDecimal amount;
    try {
      amount = amountRaw.isEmpty() ? BigDecimal.ZERO : new BigDecimal(amountRaw);
    } catch (NumberFormatException ex) {
      return ResponseEntity.badRequest().body(Map.of("error", "amount 必须是合法十进制金额"));
    }
    if (amount.compareTo(BigDecimal.ZERO) < 0) {
      return ResponseEntity.badRequest().body(Map.of("error", "amount 不能为负数"));
    }
    if (!idemKey.isEmpty() && idempotent.containsKey(idemKey)) {
      return ResponseEntity.ok(idempotent.get(idemKey));
    }

    Map<String, Object> row = new LinkedHashMap<>();
    row.put("id", "INV-" + seq.getAndIncrement());
    row.put("formType", formType);
    row.put("fundCode", fundCode);
    row.put("amount", amount.setScale(2, RoundingMode.HALF_UP).toPlainString());
    row.put("enterprise", stringVal(body.get("enterprise")).isEmpty() ? "ENT-DEFAULT" : stringVal(body.get("enterprise")));
    records.add(row);
    if (!idemKey.isEmpty()) {
      idempotent.put(idemKey, row);
    }
    return ResponseEntity.status(HttpStatus.CREATED).body(row);
  }

  private static String stringVal(Object v) {
    return v == null ? "" : String.valueOf(v).trim();
  }
}
`

	testJava := `package com.gzw.supervision;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;

@SpringBootTest
@AutoConfigureMockMvc
class SupervisionApplicationTest {
  @Autowired
  private MockMvc mockMvc;

  @Test
  void healthzReturnsOk() throws Exception {
    mockMvc.perform(get("/healthz"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"));
  }

  @Test
  void metaReturnsJavaVueStack() throws Exception {
    mockMvc.perform(get("/api/v1/meta"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"));
  }

  @Test
  void investFormCreateAndListIsIdempotent() throws Exception {
    String payload = "{\"formType\":\"FG-01\",\"fundCode\":\"FUND-2026-01\",\"amount\":\"12345.67\",\"idempotencyKey\":\"k-001\"}";
    mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isCreated())
        .andExpect(jsonPath("$.fundCode").value("FUND-2026-01"))
        .andExpect(jsonPath("$.amount").value("12345.67"));

    mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.fundCode").value("FUND-2026-01"));

    mockMvc.perform(get("/api/v1/invest/forms"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.total").value(1));
  }

  @Test
  void investFormRejectsNegativeAmount() throws Exception {
    String badPayload = "{\"formType\":\"FG-02\",\"fundCode\":\"FUND-BAD\",\"amount\":\"-10.00\"}";
    mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(badPayload))
        .andExpect(status().isBadRequest())
        .andExpect(jsonPath("$.error").exists());
  }
}
`

	pkgJSON := `{
  "name": "supervision-frontend",
  "private": true,
  "type": "module",
  "scripts": {
    "build": "vite build"
  },
  "dependencies": {
    "vue": "3.5.13"
  },
  "devDependencies": {
    "@vitejs/plugin-vue": "5.2.1",
    "typescript": "5.9.3",
    "vite": "6.0.7"
  }
}
`

	viteCfg := `import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig({
  plugins: [vue()],
  base: './',
});
`

	indexHTML := fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width,initial-scale=1" />
  <title>%s · Vue 3 + Java Spring Boot 3</title>
</head>
<body>
  <div id="app"></div>
  <script type="module" src="/src/main.ts"></script>
</body>
</html>
`, unitName)

	mainTS := `import { createApp } from 'vue';
import App from './App.vue';

createApp(App).mount('#app');
`

	appVue := fmt.Sprintf(`<script setup lang="ts">
import { onMounted, ref } from 'vue';

interface InvestFormRow {
  id: string;
  formType: string;
  fundCode: string;
  amount: string;
  enterprise: string;
}

const meta = ref<{ unitName: string; title: string; stack: string } | null>(null);
const forms = ref<InvestFormRow[]>([]);
const fundCode = ref('FUND-2026-01');
const formType = ref('FG-01');
const amount = ref('1000.00');
const err = ref('');

async function loadAll() {
  const [m, l] = await Promise.all([
    fetch('/api/v1/meta').then((r) => r.json()),
    fetch('/api/v1/invest/forms').then((r) => r.json()),
  ]);
  meta.value = m;
  forms.value = l.items || [];
}

async function submitForm() {
  err.value = '';
  const resp = await fetch('/api/v1/invest/forms', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      formType: formType.value,
      fundCode: fundCode.value,
      amount: amount.value,
      idempotencyKey: formType.value + ':' + fundCode.value + ':' + amount.value,
    }),
  });
  const data = await resp.json();
  if (!resp.ok) {
    err.value = data.error || '提交失败';
    return;
  }
  await loadAll();
}

onMounted(loadAll);
</script>

<template>
  <main style="max-width: 820px; margin: 24px auto; font-family: -apple-system, sans-serif; padding: 0 16px;">
    <h2>%s</h2>
    <p style="color: #555;">当前运行技术栈：<b>{{ meta?.stack || 'Vue 3 + Java Spring Boot 3' }}</b> · {{ meta?.title || %s }}</p>
    <section style="border: 1px solid #e2e6ee; border-radius: 10px; padding: 14px; margin: 14px 0;">
      <h3>投资台账填报（FG-01 ~ FG-07）</h3>
      <div style="display: flex; gap: 8px; flex-wrap: wrap; margin-top: 8px;">
        <select v-model="formType">
          <option value="FG-01">FG-01 基金基本情况</option>
          <option value="FG-02">FG-02 合伙人明细</option>
          <option value="FG-07">FG-07 退出台账</option>
        </select>
        <input v-model="fundCode" placeholder="基金编码" />
        <input v-model="amount" placeholder="金额（十进制）" />
        <button type="button" @click="submitForm">提交填报</button>
      </div>
      <p v-if="err" style="color: #c93b3b;">{{ err }}</p>
    </section>
    <section style="border: 1px solid #e2e6ee; border-radius: 10px; padding: 14px;">
      <h3>已提交记录（{{ forms.length }}）</h3>
      <ul>
        <li v-for="row in forms" :key="row.id">{{ row.id }} · {{ row.formType }} · {{ row.fundCode }} · ¥{{ row.amount }}</li>
      </ul>
    </section>
  </main>
</template>
`, unitName, javaStringLiteral(title))

	return []File{
		{Path: "backend/pom.xml", Content: pomXML},
		{Path: "backend/src/main/resources/application.yml", Content: appYML},
		{Path: "backend/src/main/java/com/gzw/supervision/SupervisionApplication.java", Content: appJava},
		{Path: "backend/src/main/java/com/gzw/supervision/HealthController.java", Content: healthJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestController.java", Content: investJava},
		{Path: "backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java", Content: testJava},
		{Path: "frontend/package.json", Content: pkgJSON},
		{Path: "frontend/vite.config.js", Content: viteCfg},
		{Path: "frontend/index.html", Content: indexHTML},
		{Path: "frontend/src/main.ts", Content: mainTS},
		{Path: "frontend/src/App.vue", Content: appVue},
	}
}
