package @@pkg@@;

import java.util.*;
import org.springframework.stereotype.Repository;
import pbc.modules.@@module@@.repository.@@entity@@QueryRepository;
import pbc.modules.@@module@@.domain.@@entity@@;

@Repository
class @@entity@@Queries implements @@entity@@QueryRepository {
  private final @@entity@@SqlMapper sql;

  @@entity@@Queries(@@entity@@SqlMapper sql) { this.sql = sql; }

  public Page search(String scope, String q, int page, int size, String sort, boolean desc) {
    if (!Set.of("id", @@allowed@@).contains(sort)) throw new IllegalArgumentException("未知排序字段");
    var totals = sql.totals(scope, q);
    var rows = sql.page(scope, q, sort, desc, size, (long)(page - 1) * size).stream()
        .map(r -> new Row(r.domain(), r.scopeName)).toList();
    return new Page(rows, totals.count(), @@amount@@);
  }

  public Optional<@@entity@@> find(String scope, String id) {
    return Optional.ofNullable(sql.detail(scope, id)).map(@@entity@@Record::domain);
  }
}
