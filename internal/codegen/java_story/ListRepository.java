package [[.Root]].[[.Module]];

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.springframework.context.annotation.DependsOn;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Repository;

@Repository("[[.Module]]Repository")
@DependsOn("schemaMigrationRunner")
class ListRepository {
  private static final String FIELDS = "[[range .Columns]][[if .Label]][[if ne .Name $.Key]][[.Name]], [[end]][[end]][[end]][[.Key]] FROM [[.Table]]";
  private static final String ORDER = " ORDER BY [[.Key]]";
  private final JdbcTemplate jdbc;

  ListRepository(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  List<Map<String, String>> all() {
    return jdbc.query("SELECT " + FIELDS + ORDER, this::row);
  }

  List<Map<String, String>> scoped(String column, String value) {
    // 列名只来自生成时校验的服务端角色规则，实际作用域始终作为 JDBC 参数绑定。
    return jdbc.query("SELECT " + column + ", " + FIELDS + " WHERE " + column + " = ?" + ORDER, rows -> {
      List<Map<String, String>> result = new ArrayList<>();
      while (rows.next()) {
        // MySQL 的业务列排序规则可能折叠大小写，登录主体的授权范围按完整标识匹配。
        if (value.equals(rows.getString(1))) {
          result.add(row(rows, result.size()));
        }
      }
      return result;
    }, value);
  }

  private Map<String, String> row(ResultSet rs, int ignored) throws SQLException {
    Map<String, String> row = new LinkedHashMap<>();
    row.put([[java .Key]], rs.getString([[java .Key]]));
[[range .Columns]][[if .Label]][[if ne .Name $.Key]]    row.put([[java .Name]], rs.getString([[java .Name]]));
[[end]][[end]][[end]]    return row;
  }
}
