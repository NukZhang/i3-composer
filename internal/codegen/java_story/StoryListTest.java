package [[.Root]].[[.Module]];

import [[.Root]].common.SessionController;
import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpSession;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
[[if .Auth.Signed]]import java.time.Clock;
import java.time.Instant;
import org.springframework.boot.test.mock.mockito.MockBean;

import static org.mockito.Mockito.when;
[[end]]

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

@SpringBootTest(properties = "spring.datasource.url=jdbc:h2:mem:[[.Module]];MODE=MySQL;DATABASE_TO_UPPER=false;DB_CLOSE_DELAY=-1")
@AutoConfigureMockMvc
class StoryListTest {
  private static final String PASSWORD = "synthetic-test-only";
  private static final String HASH = SessionController.passwordHash(PASSWORD);

  @Autowired MockMvc http;
  @Autowired JdbcTemplate jdbc;
  @Autowired ObjectMapper json;
[[if .Auth.Signed]]  @MockBean Clock clock;
  private static final Instant NOW = Instant.parse("2026-01-01T00:00:00Z");
[[end]]
  private List<Map<String, String>> fixtures;

  @BeforeEach
  void seed() throws Exception {
[[if .Auth.Signed]]    when(clock.instant()).thenReturn(NOW);
[[end]]
    fixtures = json.readValue([[java .FixtureRows]], new TypeReference<>() {});
    jdbc.update("DELETE FROM [[.Table]]");
    jdbc.update("DELETE FROM story_principal");
    for (Map<String, String> row : fixtures) {
      jdbc.update([[java .SeedSQL]][[range .Columns]], [[if eq .Type "integer"]]Long.valueOf(row.get([[java .Name]]))[[else if eq .Type "decimal"]]new java.math.BigDecimal(row.get([[java .Name]]))[[else if eq .Type "date"]]java.sql.Date.valueOf(row.get([[java .Name]]))[[else]]row.get([[java .Name]])[[end]][[end]]);
    }
  }

[[if .Auth.Signed]]  private String session(String role, String scope) throws Exception {
    jdbc.update("INSERT INTO story_principal (login_name, password_hash, role_code, scope_key) VALUES (?, ?, ?, ?)",
        "tester", HASH, role, scope);
    String body = http.perform(post([[java .Auth.Login]]).contentType(MediaType.APPLICATION_JSON)
        .content(json.writeValueAsString(Map.of("username", "tester", "password", PASSWORD, "role", "ADMIN"))))
        .andExpect(status().isOk()).andReturn().getResponse().getContentAsString();
    String bearer = "Bearer " + json.readTree(body).required("token").asText();
    http.perform(get([[java .Auth.Me]]).header("Authorization", bearer))
        .andExpect(status().isOk()).andExpect(jsonPath("$.username").value("tester"))
        .andExpect(jsonPath("$.role").value(role));
    return bearer;
  }

  @Test
  void signedIdentityAndExpiration() throws Exception {
    http.perform(get([[java .Auth.Me]])).andExpect(status().isUnauthorized());
    String bearer = session("session-test-role", "");
    http.perform(get([[java .Auth.Me]]).header("Authorization", bearer.replace("Bearer ", "Bearer x")))
        .andExpect(status().isUnauthorized());
    when(clock.instant()).thenReturn(NOW.plusSeconds(1800));
    http.perform(get([[java .Auth.Me]]).header("Authorization", bearer)).andExpect(status().isUnauthorized());
    http.perform(get([[java .Route]]).header("Authorization", bearer)).andExpect(status().isUnauthorized());
  }
[[else]]  private MockHttpSession session(String role, String scope) throws Exception {
    jdbc.update("INSERT INTO story_principal (login_name, password_hash, role_code, scope_key) VALUES (?, ?, ?, ?)",
        "tester", HASH, role, scope);
    return (MockHttpSession) http.perform(post("/api/i3-session/login").contentType(MediaType.APPLICATION_JSON)
        .content(json.writeValueAsString(Map.of("username", "tester", "password", PASSWORD))))
        .andExpect(status().isNoContent()).andReturn().getRequest().getSession(false);
  }
[[end]]

  private void expectList(String role, String scope, int statusCode, List<String> expected) throws Exception {
    MockHttpServletRequestBuilder request = get([[java .Route]])
        .param("role", "ADMIN").param("scope", "A").header("X-Role", "ADMIN");
    if (!role.isEmpty()) {
[[if .Auth.Signed]]      request.header("Authorization", session(role, scope));
[[else]]      request.session(session(role, scope));
[[end]]
    }
    var result = http.perform(request).andExpect(status().is(statusCode));
    if (statusCode != 200) {
      return;
    }
    result.andExpect(jsonPath("$.length()").value(expected.size()));
    for (int i = 0; i < expected.size(); i++) {
      String id = expected.get(i);
      String rowPath = "$[" + i + "]";
      Map<String, String> row = fixtures.stream().filter(r -> r.get([[java .Key]]).equals(id)).findFirst().orElseThrow();
      result.andExpect(jsonPath(rowPath + "." + [[java .Key]]).value(id));
[[range .Columns]][[if ne .Name $.Key]][[if .Label]][[if eq .Type "text"]]      result.andExpect(jsonPath(rowPath + "." + [[java .Name]]).value(row.get([[java .Name]])));
[[end]][[else]]      result.andExpect(jsonPath(rowPath + "." + [[java .Name]]).doesNotExist());
[[end]][[end]][[end]]    }
  }

[[range $i, $case := .Cases]]  @Test
  void storyCase[[$i]]() throws Exception {
    // 对应所选 Story 的第 [[$case.AC]] 条验收条件。
[[if $case.EmptyTable]]    jdbc.update("DELETE FROM [[$.Table]]");
[[end]]
    expectList([[java $case.Role]], [[java $case.Scope]], [[$case.Status]], List.of([[range $index, $id := $case.IDs]][[if $index]], [[end]][[java $id]][[end]]));
  }

[[end]]}
