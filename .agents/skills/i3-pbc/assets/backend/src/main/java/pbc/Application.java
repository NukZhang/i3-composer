package pbc;

import java.util.Map;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.web.context.WebServerInitializedEvent;
import org.springframework.context.ApplicationListener;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.scheduling.annotation.EnableScheduling;
import org.springframework.web.bind.annotation.*;

@EnableScheduling
@SpringBootApplication
@RestController
public class Application {
  private final JdbcTemplate db;

  public Application(JdbcTemplate db) { this.db = db; }

  @GetMapping("/healthz")
  Map<String, String> health() {
    db.queryForList("SELECT id FROM @@table@@ WHERE 1=0");
    return Map.of("status", "ok");
  }

  public static void main(String[] args) {
    var app = new SpringApplication(Application.class);
    String addr = System.getenv("ADDR");
    if (addr != null && !addr.isBlank()) {
      int i = addr.lastIndexOf(':');
      if (i > 0) System.setProperty("server.address", addr.substring(0, i));
      System.setProperty("server.port", addr.substring(i + 1));
    }
    app.addListeners((ApplicationListener<WebServerInitializedEvent>) event ->
        System.err.println("listen=" + event.getApplicationContext().getEnvironment()
            .getProperty("server.address") + ":" + event.getWebServer().getPort()));
    app.run(args);
  }
}
