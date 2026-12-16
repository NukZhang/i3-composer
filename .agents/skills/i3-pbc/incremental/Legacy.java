package @@package@@.repository;

import java.util.List;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

@Repository
public class @@type@@Repository {
  private final JdbcTemplate db;

  public @@type@@Repository(JdbcTemplate db) { this.db = db; }

  public List<@@java@@> values(String id) {
    return db.queryForList("@@jdbcSelect@@", @@java@@.class, id);
  }

  public int save(String id, @@java@@ value, String key) {
    return db.update("@@jdbcSave@@", @@args@@);
  }
}
