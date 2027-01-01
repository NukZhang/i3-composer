package pbc;

import pbc.infrastructure.dapr.Dapr;
import pbc.infrastructure.security.SessionController;
@@write@@
import pbc.infrastructure.messaging.Outbox;
@@end@@

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.*;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.*;
import org.junit.jupiter.api.*;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.mock.mockito.MockBean;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpSession;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.web.client.RestClientException;

@SpringBootTest(properties={
    "spring.datasource.url=@@testURL@@",
    "spring.datasource.driver-class-name=org.h2.Driver", "spring.flyway.locations=classpath:db/migration/common",
    "ginloop.security.trust-gateway-headers=false",
    "spring.datasource.username=sa","spring.datasource.password=",
    "pbc.dispatch=false"})
@AutoConfigureMockMvc
class @@entity@@Test {
  @Autowired MockMvc http;
  @Autowired JdbcTemplate db;
  @MockBean Dapr dapr;
  static final String API = "/api/@@slug@@";
  static final String HASH = SessionController.passwordHash("fixture-only");

  @BeforeEach void reset() {
    db.update("DELETE FROM pbc_principal");
    db.update("DELETE FROM pbc_scope");
    db.update("DELETE FROM @@table@@");
@@write@@
    db.update("DELETE FROM pbc_outbox");
@@end@@
    @@seed@@
  }

  MockHttpSession login(String role, String scope) throws Exception {
    db.update("DELETE FROM pbc_principal");
    db.update("INSERT INTO pbc_principal (login_name,password_hash,role_code,scope_key) VALUES (?, ?, ?, ?)", "case", HASH, role, scope);
    var result = http.perform(post("/api/i3-session/login").contentType("application/json")
        .content("""
          {"username":"case","password":"fixture-only"}
          """)).andExpect(status().isNoContent()).andReturn();
    return (MockHttpSession) result.getRequest().getSession(false);
  }

  @Test void ignoresForgedGatewayHeaders() throws Exception {
    http.perform(get("/api/security/context").session(login("@@firstRole@@","east"))
        .header("X-User-Id","fake").header("X-Tenant-Id","fake").header("X-User-Roles","fake")
        .header("X-Org-Scope","fake").header("X-Trace-Id","fake")
        .header("X-Project-Id","fake").header("X-Agent-Id","fake"))
        .andExpect(status().isOk()).andExpect(jsonPath("$.source").value("session"))
        .andExpect(jsonPath("$.tenantId").value("default")).andExpect(jsonPath("$.userId").value("case"))
        .andExpect(jsonPath("$.roles[0]").value("@@firstRole@@")).andExpect(jsonPath("$.orgScope").value("east"))
        .andExpect(jsonPath("$.projectId").isEmpty()).andExpect(jsonPath("$.agentId").isEmpty())
        .andExpect(header().string("X-Trace-Id", org.hamcrest.Matchers.not("fake")));
    assertNull(pbc.infrastructure.security.SecurityContextHolder.current());
  }

  @Test void rejectsForgedRole() throws Exception {
    http.perform(get(API).param("role","admin")).andExpect(status().isForbidden());
    http.perform(get(API).session(login("unmapped-role","east"))).andExpect(status().isForbidden());
    verifyNoInteractions(dapr);
  }

  @Test void rejectsInvalidPaginationAndSort() throws Exception {
    var session = login("@@firstRole@@","@@firstScope@@");
    http.perform(get(API).session(session).param("size","101")).andExpect(status().isBadRequest());
    http.perform(get(API).session(session).param("sort","id desc")).andExpect(status().isBadRequest());
  }

  @@cases@@
@@write@@
@@unique@@
  @Test void rejectsDuplicateWithoutEvent() throws Exception {
    String body = @@body@@;
    var session = login("@@writer@@","east");
    http.perform(post(API).session(session).contentType("application/json").content(body))
        .andExpect(status().isCreated());
    int rows = db.queryForObject("SELECT COUNT(*) FROM @@table@@", Integer.class);
    http.perform(post(API).session(session).contentType("application/json").content(body))
        .andExpect(status().isConflict());
    assertEquals(rows, db.queryForObject("SELECT COUNT(*) FROM @@table@@", Integer.class));
    assertEquals(1, db.queryForObject("SELECT COUNT(*) FROM pbc_outbox", Integer.class));
  }

@@endunique@@
  @Test void writesAndRetries() throws Exception {
    String body = @@body@@;
    http.perform(post(API).session(login("unmapped-role","east"))
        .contentType("application/json").content(body)).andExpect(status().isForbidden());
    var session = login("@@writer@@","east");
    http.perform(post(API).session(session).contentType("application/json").content("{}"))
        .andExpect(status().isBadRequest());
    assertEquals(0, db.queryForObject("SELECT COUNT(*) FROM pbc_outbox", Integer.class));
    var result = http.perform(post(API).session(session).contentType("application/json").content(body))
        .andExpect(status().isCreated()).andReturn();
    var id = new com.fasterxml.jackson.databind.ObjectMapper()
        .readTree(result.getResponse().getContentAsByteArray()).get("id").asText();
    assertEquals(1, db.queryForObject("SELECT COUNT(*) FROM @@table@@ WHERE scope_key=? AND id=?",
        Integer.class, "east", id));
    String key = db.queryForObject("SELECT event_id FROM pbc_outbox", String.class);
    var relay = new Outbox(db, dapr);
    doThrow(new RestClientException("offline")).doNothing().when(dapr).publish(key, id);
    relay.flush();
    assertEquals(key, db.queryForObject("SELECT event_id FROM pbc_outbox", String.class));
    relay.flush();
    verify(dapr,times(2)).publish(key, id);
    assertEquals(0, db.queryForObject("SELECT COUNT(*) FROM pbc_outbox", Integer.class));
  }
@@end@@
}
