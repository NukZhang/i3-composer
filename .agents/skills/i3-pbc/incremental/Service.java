package @@package@@.service;

import java.util.*;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.web.server.ResponseStatusException;
import pbc.infrastructure.security.SessionController.Principal;
import pbc.modules.@@module@@.api.@@entity@@Facade;
import @@package@@.repository.@@type@@Repository;

@Service
public class @@type@@Service {
  private final @@entity@@Facade parent;
  private final @@type@@Repository rows;
  private final JdbcTemplate events;

  public @@type@@Service(@@entity@@Facade parent, @@type@@Repository rows, JdbcTemplate events) {
    this.parent = parent;
    this.rows = rows;
    this.events = events;
  }

  public record Result(List<@@java@@> values, Long total) {}

  @Transactional(readOnly=true)
  public Result read(String id, Principal user) {
    parent.detail(user, id);
    return result(id);
  }

  private Result result(String id) {
    var values = rows.values(id);
    return new Result(values, @@total@@);
  }

  @Transactional
  public Result save(String id, @@java@@ value, Principal user) {
    if (!parent.canCreate(user)) throw new ResponseStatusException(HttpStatus.FORBIDDEN);
    parent.detail(user, id);
    String key = UUID.randomUUID().toString();
    if (rows.save(id, value, key) != 1) throw new ResponseStatusException(HttpStatus.CONFLICT);
    events.update("INSERT INTO pbc_outbox(event_id, entity_id, event_type) VALUES (?, ?, ?)",
        key, id, "@@topic@@");
    return result(id);
  }
}
