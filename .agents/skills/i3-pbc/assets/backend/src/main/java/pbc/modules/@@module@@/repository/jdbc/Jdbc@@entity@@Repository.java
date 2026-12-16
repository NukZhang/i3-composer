package pbc.modules.@@module@@.repository.jdbc;

import pbc.modules.@@module@@.repository.@@entity@@Repository;
import pbc.modules.@@module@@.event.@@entity@@CreatedEvent;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;
import pbc.modules.@@module@@.domain.*;

@Repository
class Jdbc@@entity@@Repository implements @@entity@@Repository {
  private final JdbcTemplate db;

  Jdbc@@entity@@Repository(JdbcTemplate db) { this.db = db; }

  public void insert(@@entity@@ item, String scope) {
    db.update("INSERT INTO @@table@@ (id, scope_key, @@names@@, created_at) VALUES (?, ?, @@marks@@, CURRENT_TIMESTAMP)",
        item.id(), scope, @@itemValues@@);
    var event = @@entity@@CreatedEvent.forId(item.id());
    db.update("INSERT INTO pbc_outbox (event_id, entity_id) VALUES (?, ?)",
        event.eventId(), event.id());
  }
}
