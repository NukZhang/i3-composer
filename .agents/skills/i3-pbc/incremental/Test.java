package pbc;

import static org.junit.jupiter.api.Assertions.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.*;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.*;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.mock.mockito.MockBean;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;
import pbc.infrastructure.dapr.Dapr;

@SpringBootTest(properties={
    "spring.datasource.url=@@testURL@@",
    "spring.datasource.driver-class-name=org.h2.Driver", "spring.flyway.locations=classpath:db/migration/common",
    "ginloop.security.trust-gateway-headers=false",
    "spring.datasource.username=sa","spring.datasource.password=","pbc.dispatch=false"})
@AutoConfigureMockMvc
@Transactional
class @@type@@Test {
  @Autowired MockMvc http;
  @Autowired JdbcTemplate db;
  @MockBean Dapr dapr;

  @Test void acceptance() throws Exception {
    var fixtures = new @@entity@@Test();
    fixtures.db = db;
    fixtures.http = http;
    fixtures.reset();
    var session = fixtures.login("@@writer@@","@@area@@");
    String route = "@@path@@";
    String body = @@payload@@;
    http.perform(post(route,"@@hidden@@").session(session).contentType("application/json").content(body))
        .andExpect(status().isNotFound());
    http.perform(post(route,"@@id@@").session(fixtures.login("@@reader@@","@@area@@"))
        .contentType("application/json").content(body)).andExpect(status().isForbidden());
    http.perform(post(route,"@@id@@").session(fixtures.login("@@writer@@","@@area@@"))
        .contentType("application/json").content(body)).andExpect(status().isOk());
    http.perform(get(route,"@@id@@").session(fixtures.login("@@writer@@","@@area@@")))
        .andExpect(status().isOk()).andExpect(jsonPath("$.values[0]").value(@@sample@@))@@assertTotal@@;
    assertEquals("@@topic@@", db.queryForObject("SELECT event_type FROM pbc_outbox", String.class));
  }
}
