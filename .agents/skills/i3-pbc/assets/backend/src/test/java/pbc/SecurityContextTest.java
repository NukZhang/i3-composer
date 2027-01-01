package pbc;

import pbc.infrastructure.security.*;
import org.junit.jupiter.api.Test;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import static org.junit.jupiter.api.Assertions.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.*;

class SecurityContextTest {
  @Test void trustedGateway() throws Exception {
    var sessions = new SessionController(null);
    var http = MockMvcBuilders.standaloneSetup(sessions)
        .addInterceptors(new SecurityContextInterceptor(sessions, true, "default")).build();
    http.perform(get("/api/security/context").header("X-User-Id","user1").header("X-Tenant-Id","north")
        .header("X-User-Roles","buyer, director").header("X-Org-Scope","east")
        .header("X-Project-Id","project").header("X-Agent-Id","agent").header("X-Trace-Id","trace"))
        .andExpect(status().isOk()).andExpect(header().string("X-Trace-Id","trace"))
        .andExpect(content().json("""
          {"tenantId":"north","userId":"user1","roles":["buyer","director"],"orgScope":"east",
           "projectId":"project","agentId":"agent","traceId":"trace","source":"gateway-header"}
          """,true));
    assertNull(SecurityContextHolder.current());
    http.perform(get("/api/security/context").header("X-User-Id","another"))
        .andExpect(jsonPath("$.tenantId").value("default")).andExpect(jsonPath("$.roles").isEmpty());
    http.perform(get("/api/security/context")).andExpect(status().isForbidden());
    assertNull(SecurityContextHolder.current());
  }
}
