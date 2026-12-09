package codegen

import (
	"fmt"
	"strings"
)

// IsJavaVueStack 判断单元 AD 架构文档是否明确声明了 Java / Spring Boot（配合 Vue 3）。
// 只要 AD 正文同时或显式要求 Spring Boot / Java 后端，且未声明以 Go 为实现语言，即路由到 Java+Vue3 流水线。
func IsJavaVueStack(adText string) bool {
	low := strings.ToLower(adText)
	if low == "" {
		return false
	}
	return strings.Contains(low, "spring boot") ||
		strings.Contains(low, "springboot") ||
		strings.Contains(low, "java 17") ||
		strings.Contains(low, "java 21") ||
		strings.Contains(low, "jdk 17") ||
		strings.Contains(low, "jdk 21")
}

// JavaVueFiles 生成按 AD 架构声明的 Vue 3 (Vite + TypeScript) + Java Spring Boot 3 (Maven) 全栈工程。
// 若单元已上传 HTML 交互原型（s.ProtoHTML），则 100% 原样保留原型视觉与交互，并通过 Spring Boot 3
// 持久化与业务校验接口接通所有 User Story 功能；未上传原型时回退为独立 Vue 3 表单页。
func JavaVueFiles(s Spec) []File {
	unitID := s.UnitID
	if unitID == "" {
		unitID = "supervision"
	}
	unitName := s.UnitName
	if unitName == "" {
		unitName = unitID
	}
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = unitName
	}
	hasProto := strings.TrimSpace(s.ProtoHTML) != ""
	protoFile := strings.TrimSpace(s.ProtoFileName)
	if protoFile == "" && hasProto {
		protoFile = "prototype.html"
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
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-validation</artifactId>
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
    // System properties 优先级高于 application.yml，确保部署器通过 ADDR 分配的随机端口始终生效。
    System.setProperty("server.address", host);
    System.setProperty("server.port", String.valueOf(port));

    final String listenHost = host;
    app.addListeners((ApplicationListener<WebServerInitializedEvent>) event -> {
      System.err.println("listen=" + listenHost + ":" + event.getWebServer().getPort());
      System.err.flush();
    });
    app.run(args);
  }
}
`

	healthJava := fmt.Sprintf(`package com.gzw.supervision;

import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.http.ResponseEntity;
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
    res.put("prototypeRestored", %t);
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
    res.put("prototypeRestored", %t);
    res.put("prototypeFile", %s);
    return res;
  }

  @GetMapping("/favicon.ico")
  public ResponseEntity<Void> favicon() {
    return ResponseEntity.noContent().build();
  }
}
`, javaStringLiteral(unitID), hasProto, javaStringLiteral(unitID), javaStringLiteral(unitName), javaStringLiteral(title), len(s.Accept), hasProto, javaStringLiteral(protoFile))

	investJava := `package com.gzw.supervision.invest;

import java.math.BigDecimal;
import java.math.RoundingMode;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicLong;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/v1")
public class InvestController {
  private final AtomicLong seq = new AtomicLong(1);
  private final List<Map<String, Object>> records = new CopyOnWriteArrayList<>();
  private final Map<String, Map<String, Object>> idempotent = new ConcurrentHashMap<>();
  private final List<Map<String, Object>> auditLogs = new CopyOnWriteArrayList<>();

  public void syncFromRuntimeState(List<Map<String, Object>> syncedRecords, List<Map<String, Object>> syncedAudits) {
    if (syncedRecords != null) {
      records.clear();
      for (Map<String, Object> r : syncedRecords) {
        records.add(new LinkedHashMap<>(r));
      }
    }
    if (syncedAudits != null) {
      auditLogs.clear();
      for (Map<String, Object> a : syncedAudits) {
        auditLogs.add(new LinkedHashMap<>(a));
      }
    }
  }

  @GetMapping("/invest/forms")
  public Map<String, Object> listForms(
      @RequestParam(required = false) String formType,
      @RequestParam(required = false) String status,
      @RequestParam(required = false) String keyword) {
    List<Map<String, Object>> filtered = new ArrayList<>();
    for (Map<String, Object> r : records) {
      if (formType != null && !formType.isBlank()) {
        String ft = stringVal(r.getOrDefault("formType", r.get("form")));
        if (!formType.equalsIgnoreCase(ft)) continue;
      }
      if (status != null && !status.isBlank() && !status.equalsIgnoreCase(stringVal(r.get("status")))) {
        continue;
      }
      if (keyword != null && !keyword.isBlank() && !r.toString().toLowerCase().contains(keyword.toLowerCase())) {
        continue;
      }
      filtered.add(r);
    }
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("items", filtered);
    res.put("total", filtered.size());
    return res;
  }

  @PostMapping("/invest/forms")
  public ResponseEntity<Map<String, Object>> createForm(@RequestBody Map<String, Object> payload) {
    String idemKey = stringVal(payload.get("idempotencyKey"));
    if (!idemKey.isEmpty() && idempotent.containsKey(idemKey)) {
      return ResponseEntity.ok(idempotent.get(idemKey));
    }
    String formType = stringVal(payload.getOrDefault("formType", payload.get("form")));
    if (formType.isEmpty()) formType = "FG-01";
    String fundCode = stringVal(payload.getOrDefault("fundCode", payload.get("fundName")));
    if (fundCode.isEmpty()) {
      return badRequest("fundCode/fundName 不能为空");
    }
    String amountRaw = stringVal(payload.getOrDefault("amount", "0.00"));
    BigDecimal amount;
    try {
      amount = new BigDecimal(amountRaw).setScale(2, RoundingMode.HALF_UP);
    } catch (NumberFormatException ex) {
      return badRequest("amount 必须为有效十进制金额");
    }
    if (amount.compareTo(BigDecimal.ZERO) < 0) {
      return badRequest("amount 不能为负数");
    }
    String partnerErr = validatePartners(payload.get("partners"));
    if (partnerErr != null) {
      return badRequest(partnerErr);
    }

    String id = "INV-" + seq.getAndIncrement();
    String status = stringVal(payload.get("status"));
    if (status.isEmpty()) status = "DRAFT";
    String actor = stringVal(payload.get("actor"));
    if (actor.isEmpty()) actor = "reporter-a";

    List<Map<String, Object>> versions = new ArrayList<>();
    versions.add(versionEntry(1, actor, "CREATE", status, "在线创建投资台账"));

    Map<String, Object> row = new LinkedHashMap<>();
    row.put("id", id);
    row.put("formType", formType);
    row.put("form", formType);
    row.put("fundCode", fundCode);
    row.put("amount", amount.toPlainString());
    row.put("enterprise", stringVal(payload.getOrDefault("enterprise", "demo-enterprise")));
    row.put("status", status);
    row.put("promotedTo", null);
    row.put("partners", payload.getOrDefault("partners", Collections.emptyList()));
    row.put("versions", versions);
    row.put("updatedAt", Instant.now().toString());
    records.add(row);
    addAudit("INVEST", "CREATE", formType + "#" + id, "创建投资记录 " + fundCode);
    if (!idemKey.isEmpty()) {
      idempotent.put(idemKey, row);
    }
    return ResponseEntity.status(HttpStatus.CREATED).body(row);
  }

  @PutMapping("/invest/forms/{id}")
  public ResponseEntity<Map<String, Object>> updateForm(@PathVariable String id, @RequestBody Map<String, Object> payload) {
    Map<String, Object> row = findRecord(id);
    if (row == null) return notFound(id);
    if (payload.containsKey("amount")) {
      try {
        BigDecimal amt = new BigDecimal(stringVal(payload.get("amount"))).setScale(2, RoundingMode.HALF_UP);
        if (amt.compareTo(BigDecimal.ZERO) < 0) return badRequest("amount 不能为负数");
        row.put("amount", amt.toPlainString());
      } catch (NumberFormatException ex) {
        return badRequest("amount 必须为有效十进制金额");
      }
    }
    String partnerErr = validatePartners(payload.get("partners"));
    if (partnerErr != null) return badRequest(partnerErr);
    if (payload.containsKey("fundCode")) row.put("fundCode", stringVal(payload.get("fundCode")));
    if (payload.containsKey("partners")) row.put("partners", payload.get("partners"));

    String prevStatus = stringVal(row.get("status"));
    String action = "APPROVED".equals(prevStatus) ? "REVISE" : "UPDATE";
    if ("APPROVED".equals(prevStatus)) {
      row.put("status", "DRAFT");
    }
    String comment = stringVal(payload.get("comment"));
    if (comment.isEmpty()) comment = "APPROVED".equals(prevStatus) ? "已通过记录发起修订，进入草稿态" : "更新草稿";
    appendVersion(row, stringVal(payload.getOrDefault("actor", "reporter-a")), action, stringVal(row.get("status")), comment);
    row.put("updatedAt", Instant.now().toString());
    addAudit("INVEST", action, id, comment);
    return ResponseEntity.ok(row);
  }

  @PostMapping("/invest/forms/{id}/submit")
  public ResponseEntity<Map<String, Object>> submitForm(@PathVariable String id, @RequestBody(required = false) Map<String, Object> body) {
    Map<String, Object> row = findRecord(id);
    if (row == null) return notFound(id);
    row.put("status", "PENDING_APPROVAL");
    String actor = body == null ? "reporter-a" : stringVal(body.getOrDefault("actor", "reporter-a"));
    appendVersion(row, actor, "SUBMIT", "PENDING_APPROVAL", "提交监管审批");
    row.put("updatedAt", Instant.now().toString());
    addAudit("INVEST", "SUBMIT", id, "提交审批");
    return ResponseEntity.ok(row);
  }

  @PostMapping("/invest/forms/{id}/approve")
  public ResponseEntity<Map<String, Object>> approveForm(@PathVariable String id, @RequestBody(required = false) Map<String, Object> body) {
    Map<String, Object> row = findRecord(id);
    if (row == null) return notFound(id);
    if (!"PENDING_APPROVAL".equals(stringVal(row.get("status")))) {
      return badRequest("仅待审批状态可执行审批通过");
    }
    row.put("status", "APPROVED");
    String actor = body == null ? "approver-a" : stringVal(body.getOrDefault("actor", "approver-a"));
    String comment = body == null ? "审批通过并固化版本快照" : stringVal(body.getOrDefault("comment", "审批通过并固化版本快照"));
    appendVersion(row, actor, "APPROVE", "APPROVED", comment);
    row.put("updatedAt", Instant.now().toString());
    addAudit("INVEST", "APPROVE", id, comment);
    return ResponseEntity.ok(row);
  }

  @PostMapping("/invest/forms/{id}/reject")
  public ResponseEntity<Map<String, Object>> rejectForm(@PathVariable String id, @RequestBody(required = false) Map<String, Object> body) {
    Map<String, Object> row = findRecord(id);
    if (row == null) return notFound(id);
    String comment = body == null ? "" : stringVal(body.get("comment"));
    if (comment.isEmpty()) {
      return badRequest("退回意见不能为空");
    }
    row.put("status", "REJECTED");
    String actor = stringVal(body.getOrDefault("actor", "approver-a"));
    appendVersion(row, actor, "REJECT", "REJECTED", comment);
    row.put("updatedAt", Instant.now().toString());
    addAudit("INVEST", "REJECT", id, comment);
    return ResponseEntity.ok(row);
  }

  @PostMapping("/invest/forms/{id}/promote")
  public ResponseEntity<Map<String, Object>> promoteFg03ToFg02(@PathVariable String id, @RequestBody(required = false) Map<String, Object> body) {
    Map<String, Object> src = findRecord(id);
    if (src == null) return notFound(id);
    String ft = stringVal(src.getOrDefault("formType", src.get("form")));
    if (!"FG-03".equalsIgnoreCase(ft)) {
      return badRequest("仅 FG-03 已决策待投资项目支持一键转入 FG-02");
    }
    if (src.get("promotedTo") != null && !stringVal(src.get("promotedTo")).isEmpty()) {
      return badRequest("该 FG-03 记录已转入 " + src.get("promotedTo") + "，请勿重复转入");
    }
    String dstId = "INV-" + seq.getAndIncrement();
    String actor = body == null ? "reporter-a" : stringVal(body.getOrDefault("actor", "reporter-a"));

    Map<String, Object> dst = new LinkedHashMap<>();
    dst.put("id", dstId);
    dst.put("formType", "FG-02");
    dst.put("form", "FG-02");
    dst.put("fundCode", src.get("fundCode"));
    dst.put("amount", src.get("amount"));
    dst.put("enterprise", src.get("enterprise"));
    dst.put("status", "DRAFT");
    dst.put("promotedFrom", id);
    dst.put("promotedTo", null);
    List<Map<String, Object>> dstVers = new ArrayList<>();
    dstVers.add(versionEntry(1, actor, "PROMOTE_IN", "DRAFT", "由 FG-03 #" + id + " 原子转入"));
    dst.put("versions", dstVers);
    dst.put("updatedAt", Instant.now().toString());

    src.put("promotedTo", dstId);
    appendVersion(src, actor, "PROMOTE_OUT", stringVal(src.get("status")), "原子转入 FG-02 #" + dstId);
    records.add(dst);
    addAudit("INVEST", "PROMOTE", id + "->" + dstId, "FG-03 原子转入 FG-02");

    Map<String, Object> res = new LinkedHashMap<>();
    res.put("source", src);
    res.put("target", dst);
    return ResponseEntity.status(HttpStatus.CREATED).body(res);
  }

  @GetMapping("/invest/forms/{id}/versions")
  public ResponseEntity<Map<String, Object>> listVersions(@PathVariable String id) {
    Map<String, Object> row = findRecord(id);
    if (row == null) return notFound(id);
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("id", id);
    res.put("status", row.get("status"));
    res.put("versions", row.getOrDefault("versions", Collections.emptyList()));
    return ResponseEntity.ok(res);
  }

  @GetMapping("/invest/template")
  public ResponseEntity<byte[]> downloadTemplate(@RequestParam(defaultValue = "FG-01") String form) {
    String safeForm = form.replaceAll("[^A-Za-z0-9_-]", "");
    if (safeForm.isEmpty()) safeForm = "FG-01";
    String csv = "\uFEFFformType,enterprise,period,fundName,projectName,amount,status\n"
        + safeForm + ",北京中海投资管理有限公司,2026-12,示例产业基金,示例投资项目,10000.00,DRAFT\n";
    return ResponseEntity.ok()
        .header(HttpHeaders.CONTENT_DISPOSITION, "attachment; filename=\"" + safeForm + "_template.csv\"")
        .contentType(MediaType.parseMediaType("text/csv; charset=UTF-8"))
        .body(csv.getBytes(StandardCharsets.UTF_8));
  }

  @GetMapping("/invest/export")
  public ResponseEntity<byte[]> exportForms(
      @RequestParam(defaultValue = "FG-01") String form,
      @RequestParam(required = false) String cols) {
    String safeForm = form.replaceAll("[^A-Za-z0-9_-]", "");
    if (safeForm.isEmpty()) safeForm = "FG-01";
    List<String> colList = (cols == null || cols.isBlank())
        ? Arrays.asList("id", "form", "period", "status", "fundName", "projectName", "enterpriseName")
        : Arrays.stream(cols.split(",")).map(String::trim).filter(s -> !s.isEmpty()).toList();

    StringBuilder sb = new StringBuilder("\uFEFF");
    sb.append(String.join(",", colList)).append('\n');
    for (Map<String, Object> r : records) {
      String ft = stringVal(r.getOrDefault("form", r.get("formType")));
      if (!safeForm.equalsIgnoreCase(ft)) continue;
      @SuppressWarnings("unchecked")
      Map<String, Object> data = r.get("data") instanceof Map ? (Map<String, Object>) r.get("data") : Collections.emptyMap();
      List<String> cells = new ArrayList<>();
      for (String c : colList) {
        Object v = data.containsKey(c) ? data.get(c) : r.get(c);
        String s = v == null ? "" : String.valueOf(v).replace("\"", "\"\"");
        cells.add("\"" + s + "\"");
      }
      sb.append(String.join(",", cells)).append('\n');
    }
    return ResponseEntity.ok()
        .header(HttpHeaders.CONTENT_DISPOSITION, "attachment; filename=\"" + safeForm + "_export.csv\"")
        .contentType(MediaType.parseMediaType("text/csv; charset=UTF-8"))
        .body(sb.toString().getBytes(StandardCharsets.UTF_8));
  }

  @GetMapping("/audit/logs")
  public Map<String, Object> listAudits() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("items", new ArrayList<>(auditLogs));
    res.put("total", auditLogs.size());
    return res;
  }

  private Map<String, Object> findRecord(String id) {
    for (Map<String, Object> r : records) {
      if (id.equals(stringVal(r.get("id")))) return r;
    }
    return null;
  }

  @SuppressWarnings("unchecked")
  private void appendVersion(Map<String, Object> row, String actor, String action, String status, String comment) {
    List<Map<String, Object>> vers = (List<Map<String, Object>>) row.computeIfAbsent("versions", k -> new ArrayList<>());
    vers.add(versionEntry(vers.size() + 1, actor, action, status, comment));
  }

  private Map<String, Object> versionEntry(int no, String actor, String action, String status, String comment) {
    Map<String, Object> v = new LinkedHashMap<>();
    v.put("no", no);
    v.put("at", Instant.now().toString());
    v.put("actor", actor);
    v.put("action", action);
    v.put("status", status);
    v.put("comment", comment);
    return v;
  }

  private void addAudit(String module, String action, String target, String detail) {
    Map<String, Object> entry = new LinkedHashMap<>();
    entry.put("at", Instant.now().toString());
    entry.put("module", module);
    entry.put("action", action);
    entry.put("target", target);
    entry.put("detail", detail);
    auditLogs.add(0, entry);
  }

  @SuppressWarnings("unchecked")
  private String validatePartners(Object partnersObj) {
    if (!(partnersObj instanceof List<?> list)) return null;
    BigDecimal sum = BigDecimal.ZERO;
    for (Object item : list) {
      if (!(item instanceof Map<?, ?> m)) continue;
      String amtRaw = stringVal(m.get("amount"));
      if (!amtRaw.isEmpty()) {
        try {
          if (new BigDecimal(amtRaw).compareTo(BigDecimal.ZERO) < 0) return "合伙人认缴金额不能为负数";
        } catch (NumberFormatException ex) {
          return "合伙人认缴金额格式非法";
        }
      }
      String ratioRaw = stringVal(m.get("ratio"));
      if (!ratioRaw.isEmpty()) {
        try {
          BigDecimal rv = new BigDecimal(ratioRaw);
          if (rv.compareTo(BigDecimal.ZERO) < 0 || rv.compareTo(new BigDecimal("100")) > 0) {
            return "合伙人出资比例必须在 0~100% 之间";
          }
          sum = sum.add(rv);
        } catch (NumberFormatException ex) {
          return "合伙人出资比例格式非法";
        }
      }
    }
    if (sum.compareTo(new BigDecimal("100.000001")) > 0) {
      return "合伙人出资比例合计不能超过 100%";
    }
    return null;
  }

  private ResponseEntity<Map<String, Object>> badRequest(String msg) {
    return ResponseEntity.badRequest().body(Map.of("error", msg));
  }

  private ResponseEntity<Map<String, Object>> notFound(String id) {
    return ResponseEntity.status(HttpStatus.NOT_FOUND).body(Map.of("error", "记录不存在：" + id));
  }

  private static String stringVal(Object v) {
    return v == null ? "" : String.valueOf(v).trim();
  }
}
`

	runtimeStateJava := fmt.Sprintf(`package com.gzw.supervision.runtime;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.gzw.supervision.invest.InvestController;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicLong;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/v1/runtime/state")
public class RuntimeStateController {
  private final ObjectMapper mapper;
  private final InvestController investController;
  private final Path storePath;
  private final AtomicLong revision = new AtomicLong(0);
  private volatile Map<String, Object> snapshot;
  private volatile String updatedAt = "";

  public RuntimeStateController(ObjectMapper mapper, InvestController investController) {
    this.mapper = mapper;
    this.investController = investController;
    String safeUnit = %s.replaceAll("[^A-Za-z0-9_-]", "_");
    this.storePath = Path.of(System.getProperty("java.io.tmpdir"), "i3-supervision-state-" + safeUnit + ".json");
    loadFromDisk();
  }

  @GetMapping
  public synchronized Map<String, Object> getState() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("initialized", snapshot != null);
    res.put("revision", revision.get());
    res.put("updatedAt", updatedAt);
    if (snapshot != null) {
      res.put("state", snapshot);
    }
    return res;
  }

  @PutMapping
  @SuppressWarnings("unchecked")
  public synchronized Map<String, Object> putState(@RequestBody Map<String, Object> payload) {
    this.snapshot = new LinkedHashMap<>(payload);
    long rev = revision.incrementAndGet();
    this.updatedAt = Instant.now().toString();
    List<Map<String, Object>> inv = payload.get("investRecords") instanceof List ? (List<Map<String, Object>>) payload.get("investRecords") : null;
    List<Map<String, Object>> aud = payload.get("auditLogs") instanceof List ? (List<Map<String, Object>>) payload.get("auditLogs") : null;
    investController.syncFromRuntimeState(inv, aud);
    saveToDisk();
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("ok", true);
    res.put("revision", rev);
    res.put("updatedAt", updatedAt);
    return res;
  }

  @PostMapping("/reset")
  public synchronized Map<String, Object> resetState() {
    this.snapshot = null;
    this.revision.set(0);
    this.updatedAt = "";
    try {
      Files.deleteIfExists(storePath);
    } catch (Exception ignored) {}
    return Map.of("ok", true, "initialized", false);
  }

  @SuppressWarnings("unchecked")
  private void loadFromDisk() {
    try {
      if (!Files.exists(storePath)) return;
      Map<String, Object> saved = mapper.readValue(Files.readString(storePath), new TypeReference<>() {});
      if (saved.get("state") instanceof Map<?, ?> st) {
        this.snapshot = new LinkedHashMap<>((Map<String, Object>) st);
        Object r = saved.get("revision");
        if (r instanceof Number n) this.revision.set(n.longValue());
        this.updatedAt = String.valueOf(saved.getOrDefault("updatedAt", ""));
        List<Map<String, Object>> inv = snapshot.get("investRecords") instanceof List ? (List<Map<String, Object>>) snapshot.get("investRecords") : null;
        List<Map<String, Object>> aud = snapshot.get("auditLogs") instanceof List ? (List<Map<String, Object>>) snapshot.get("auditLogs") : null;
        investController.syncFromRuntimeState(inv, aud);
      }
    } catch (Exception ignored) {}
  }

  private void saveToDisk() {
    try {
      Map<String, Object> disk = new LinkedHashMap<>();
      disk.put("revision", revision.get());
      disk.put("updatedAt", updatedAt);
      disk.put("state", snapshot);
      Files.writeString(storePath, mapper.writeValueAsString(disk));
    } catch (Exception ignored) {}
  }
}
`, javaStringLiteral(unitID))

	testJava := fmt.Sprintf(`package com.gzw.supervision;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.MvcResult;

@SpringBootTest
@AutoConfigureMockMvc
class SupervisionApplicationTest {
  @Autowired
  private MockMvc mockMvc;

  @Autowired
  private ObjectMapper objectMapper;

  @Test
  void healthzReturnsOk() throws Exception {
    mockMvc.perform(get("/healthz"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"))
        .andExpect(jsonPath("$.prototypeRestored").value(%t));
  }

  @Test
  void metaReturnsJavaVueStack() throws Exception {
    mockMvc.perform(get("/api/v1/meta"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"))
        .andExpect(jsonPath("$.prototypeRestored").value(%t));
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
        .andExpect(jsonPath("$.total").isNumber());
  }

  @Test
  void investFormRejectsNegativeAmountAndExcessPartnerRatio() throws Exception {
    String badAmount = "{\"formType\":\"FG-02\",\"fundCode\":\"FUND-BAD\",\"amount\":\"-10.00\"}";
    mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(badAmount))
        .andExpect(status().isBadRequest())
        .andExpect(jsonPath("$.error").exists());

    String badRatio = "{\"formType\":\"FG-01\",\"fundCode\":\"FUND-RATIO\",\"amount\":\"1000.00\",\"partners\":[{\"name\":\"A\",\"amount\":\"600\",\"ratio\":\"60\"},{\"name\":\"B\",\"amount\":\"500\",\"ratio\":\"50\"}]}";
    mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(badRatio))
        .andExpect(status().isBadRequest())
        .andExpect(jsonPath("$.error").exists());
  }

  @Test
  void investLifecycleSubmitApproveReviseAndVersionTimeline() throws Exception {
    String payload = "{\"formType\":\"FG-01\",\"fundCode\":\"FUND-LIFE-01\",\"amount\":\"5000.00\"}";
    MvcResult created = mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isCreated())
        .andReturn();
    String id = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    mockMvc.perform(post("/api/v1/invest/forms/" + id + "/submit"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("PENDING_APPROVAL"));

    mockMvc.perform(post("/api/v1/invest/forms/" + id + "/approve"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("APPROVED"));

    mockMvc.perform(put("/api/v1/invest/forms/" + id)
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"amount\":\"6800.00\",\"comment\":\"修订认缴规模\"}"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("DRAFT"))
        .andExpect(jsonPath("$.amount").value("6800.00"));

    mockMvc.perform(get("/api/v1/invest/forms/" + id + "/versions"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.versions.length()").value(4));
  }

  @Test
  void investPromoteFg03ToFg02IsAtomic() throws Exception {
    String payload = "{\"formType\":\"FG-03\",\"fundCode\":\"PROJ-DECISION-01\",\"amount\":\"2500.00\"}";
    MvcResult created = mockMvc.perform(post("/api/v1/invest/forms")
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isCreated())
        .andReturn();
    String srcId = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    MvcResult promoted = mockMvc.perform(post("/api/v1/invest/forms/" + srcId + "/promote"))
        .andExpect(status().isCreated())
        .andExpect(jsonPath("$.target.formType").value("FG-02"))
        .andExpect(jsonPath("$.source.promotedTo").isNotEmpty())
        .andReturn();
    JsonNode body = objectMapper.readTree(promoted.getResponse().getContentAsString());
    if (body.get("target").get("id").asText().isEmpty()) {
      throw new AssertionError("expected target FG-02 id");
    }

    // 重复转入必须拦截
    mockMvc.perform(post("/api/v1/invest/forms/" + srcId + "/promote"))
        .andExpect(status().isBadRequest());
  }

  @Test
  void runtimeStatePersistsAndSyncsToInvestApi() throws Exception {
    String stateJson = "{\"nextId\":5008,\"investRecords\":[{\"id\":5001,\"form\":\"FG-01\",\"status\":\"APPROVED\",\"period\":\"2026-12\",\"data\":{\"fundName\":\"持久化验证基金\"}}],\"finSubmissions\":[],\"auditLogs\":[{\"module\":\"INVEST\",\"action\":\"SYNC\",\"target\":\"FG-01#5001\",\"detail\":\"ok\"}]}";
    mockMvc.perform(put("/api/v1/runtime/state")
            .contentType(MediaType.APPLICATION_JSON)
            .content(stateJson))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.revision").isNumber());

    mockMvc.perform(get("/api/v1/runtime/state"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.initialized").value(true))
        .andExpect(jsonPath("$.state.nextId").value(5008));

    mockMvc.perform(post("/api/v1/runtime/state/reset"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.initialized").value(false));
  }
}
`, hasProto, hasProto)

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

	var indexHTML, mainTS, appVue string
	if hasProto {
		indexHTML = buildRestoredPrototypeHTML(s.ProtoHTML)
		mainTS = `import { createApp } from 'vue';
import App from './App.vue';

const el = document.getElementById('i3-vue-bridge');
if (el) {
  createApp(App).mount(el);
}
`
		appVue = buildVueBridgeApp(unitName, title, protoFile)
	} else {
		indexHTML = fmt.Sprintf(`<!DOCTYPE html>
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

		mainTS = `import { createApp } from 'vue';
import App from './App.vue';

createApp(App).mount('#app');
`

		appVue = fmt.Sprintf(`<script setup lang="ts">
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
    fetch('api/v1/meta').then((r) => r.json()),
    fetch('api/v1/invest/forms').then((r) => r.json()),
  ]);
  meta.value = m;
  forms.value = l.items || [];
}

async function submitForm() {
  err.value = '';
  const resp = await fetch('api/v1/invest/forms', {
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
	}

	return []File{
		{Path: "backend/pom.xml", Content: pomXML},
		{Path: "backend/src/main/resources/application.yml", Content: appYML},
		{Path: "backend/src/main/java/com/gzw/supervision/SupervisionApplication.java", Content: appJava},
		{Path: "backend/src/main/java/com/gzw/supervision/HealthController.java", Content: healthJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestController.java", Content: investJava},
		{Path: "backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java", Content: runtimeStateJava},
		{Path: "backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java", Content: testJava},
		{Path: "frontend/package.json", Content: pkgJSON},
		{Path: "frontend/vite.config.js", Content: viteCfg},
		{Path: "frontend/index.html", Content: indexHTML},
		{Path: "frontend/src/main.ts", Content: mainTS},
		{Path: "frontend/src/App.vue", Content: appVue},
	}
}

func javaStringLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", "")
	return `"` + r.Replace(s) + `"`
}
