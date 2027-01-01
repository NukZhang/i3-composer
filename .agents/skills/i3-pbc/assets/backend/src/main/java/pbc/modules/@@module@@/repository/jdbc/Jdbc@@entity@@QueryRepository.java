package pbc.modules.@@module@@.repository.jdbc;

import java.util.*;
import org.springframework.jdbc.core.*;
import org.springframework.stereotype.Repository;
import pbc.modules.@@module@@.repository.@@entity@@QueryRepository;
import pbc.modules.@@module@@.domain.@@entity@@;

@Repository
class Jdbc@@entity@@QueryRepository implements @@entity@@QueryRepository {
  private final JdbcTemplate db;
  private static final RowMapper<@@entity@@> MAPPER = (rs, i) ->
      new @@entity@@(rs.getString("id"), @@getters@@);

  Jdbc@@entity@@QueryRepository(JdbcTemplate db) { this.db = db; }

  public Page search(String scope, String q, int page, int size, String sort, boolean desc) {
    String column = switch (sort) {
      case "id" -> "b.id";
      @@sorts@@
      default -> throw new IllegalArgumentException("未知排序字段");
    };
    // 汇总和明细复用同一可见集。范围目录的主键保证每条业务记录只匹配一行。
    String from = " FROM @@table@@ b LEFT JOIN pbc_scope s ON b.scope_key=s.scope_key WHERE 1=1";
    List<Object> args = new ArrayList<>();
    if (scope != null) {
      from += " AND b.scope_key=?";
      args.add(scope);
    }
    if (!q.isEmpty()) {
      from += " AND POSITION(LOWER(?) IN LOWER(CONCAT_WS(' ', b.id, @@search@@, s.display_name))) > 0";
      args.add(q);
    }
    var totals = db.queryForObject("SELECT COUNT(*), @@sumSql@@" + from,
        (rs,i) -> new long[]{rs.getLong(1), rs.getLong(2)}, args.toArray());
    args.add(size);
    args.add((long) (page - 1) * size);
    var rows = db.query("SELECT b.id, @@names@@, s.display_name, b.scope_key" + from
        + " ORDER BY " + column + (desc ? " DESC" : " ASC")
        + (sort.equals("id") ? "" : ", b.id ASC") + " LIMIT ? OFFSET ?",
        (rs,i) -> new Row(MAPPER.mapRow(rs,i), Objects.requireNonNullElse(
            rs.getString("display_name"),rs.getString("scope_key"))), args.toArray());
    return new Page(rows, totals[0], @@sumValue@@);
  }

  public Optional<@@entity@@> find(String scope, String id) {
    return db.query("SELECT id, @@names@@ FROM @@table@@ WHERE id=?" +
        (scope == null ? "" : " AND scope_key=?"), MAPPER,
        scope == null ? new Object[]{id} : new Object[]{id, scope}).stream().findFirst();
  }
}
