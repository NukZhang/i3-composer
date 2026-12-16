package pbc.modules.@@module@@.dto.response;

import java.util.List;

public record @@entity@@PageResponse(List<Row> rows, long total, Long sum) {
  public record Row(@@entity@@Response item, String scopeName) {}
}
