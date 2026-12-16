package [[.Root]];

import java.util.Map;
import org.springframework.context.annotation.DependsOn;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@DependsOn("schemaMigrationRunner")
class HealthController {
  private final JdbcTemplate jdbc;

  HealthController(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  @GetMapping("/healthz")
  Map<String, Object> health() {
    jdbc.queryForObject("SELECT 1", Integer.class);
    return Map.of("ok", true, "db", "ok");
  }

  @GetMapping("/api/v1/meta")
  Map<String, Object> meta() {
    return Map.of("stack", "Vue 3 + Java Spring Boot 3", "prototypeRestored", false);
  }
}
