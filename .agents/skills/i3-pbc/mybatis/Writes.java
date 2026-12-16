package @@pkg@@;

import org.springframework.stereotype.Repository;
import org.springframework.jdbc.core.JdbcTemplate;
import pbc.modules.@@module@@.repository.@@entity@@Repository;
import pbc.modules.@@module@@.domain.@@entity@@;
import pbc.modules.@@module@@.event.@@entity@@CreatedEvent;

@Repository
class @@entity@@Writes implements @@entity@@Repository {
  private final @@entity@@SqlMapper sql;
  private final JdbcTemplate events;

  @@entity@@Writes(@@entity@@SqlMapper sql, JdbcTemplate events) {
    this.sql = sql;
    this.events = events;
  }

  public void insert(@@entity@@ item, String scope) {
    var row = new @@entity@@Record();
    row.id = item.id();
    row.scopeKey = scope;
    row.createdAt = java.time.LocalDateTime.now();
    @@assign@@
    sql.insert(row);
    var event = @@entity@@CreatedEvent.forId(item.id());
    events.update("INSERT INTO pbc_outbox (event_id, entity_id) VALUES (?, ?)",
        event.eventId(), event.id());
  }
}
