package pbc;

import java.sql.DriverManager;
import java.util.UUID;
import org.flywaydb.core.Flyway;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import static org.junit.jupiter.api.Assertions.*;

class PostgresMigrationTest {
  // 外部测试库必须显式指定。隔离到随机 schema，避免测试清空业务表。
  @Test
  @EnabledIfEnvironmentVariable(named="PBC_PG_TEST_JDBC_URL", matches="jdbc:postgresql:.+")
  void migratePostgres16() throws Exception {
    String url = System.getenv("PBC_PG_TEST_JDBC_URL");
    String schema = "test_" + UUID.randomUUID().toString().replace("-", "");
    String user = System.getenv().getOrDefault("DM_USERNAME", "pbc");
    String password = System.getenv("DM_PASSWORD");
    try (var connection = DriverManager.getConnection(url, user, password);
         var sql = connection.createStatement()) {
      assertTrue(connection.getMetaData().getDatabaseMajorVersion() >= 16);
      sql.execute("CREATE SCHEMA " + schema);
      try {
        var flyway = Flyway.configure().dataSource(url, user, password).schemas(schema)
            .locations("classpath:db/migration/common", "classpath:db/migration/postgresql").load();
        assertTrue(flyway.migrate().migrationsExecuted >= 4);
        flyway.validate();
        sql.execute("SET search_path TO " + schema + ",public");
        try (var rows = sql.executeQuery("SELECT tenant_id FROM @@table@@ LIMIT 0")) {
          assertEquals("tenant_id", rows.getMetaData().getColumnName(1));
        }
        // 复杂约束的反例由各 Story 提供，在同一个隔离 schema 内执行。
        try (var probe = getClass().getResourceAsStream("/pg-constraints.sql")) {
          if (probe != null) sql.execute(new String(probe.readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
        }
      } finally {
        sql.execute("DROP SCHEMA " + schema + " CASCADE");
      }
    }
  }
}
