package pbc.modules.project.repository.jdbc;

import java.util.Optional;
import java.util.UUID;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

@Repository
public class ApprovalStore {
  public record Entry(String requestId, String status) {}
  private final JdbcTemplate db;
  public ApprovalStore(JdbcTemplate db) { this.db = db; }

  public Optional<Entry> find(String project) {
    return db.query("SELECT request_id,decision FROM project_approval WHERE project_id=?",
        (r,n) -> new Entry(r.getString(1),r.getString(2)), project).stream().findFirst();
  }

  public Entry reserve(String project) {
    try {
      db.update("INSERT INTO project_approval(project_id,request_id,decision) VALUES (?,?,'SENDING')",
          project,UUID.randomUUID().toString());
    } catch (DuplicateKeyException concurrent) {
      // 并发提交均读取唯一索引选出的同一请求号。
      if (find(project).isEmpty()) throw concurrent;
    }
    return find(project).orElseThrow();
  }

  public void sent(String id) {
    db.update("UPDATE project_approval SET decision='PENDING' WHERE request_id=? AND decision='SENDING'",id);
  }

  public String finish(String id,String decision) {
    db.update("UPDATE project_approval SET decision=? WHERE request_id=? AND decision IN ('SENDING','PENDING')",decision,id);
    return db.query("SELECT decision FROM project_approval WHERE request_id=?",
        (r,n) -> r.getString(1),id).stream().findFirst().orElseThrow();
  }
}
