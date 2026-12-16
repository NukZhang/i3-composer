package pbc.modules.@@module@@.mapper;

import pbc.modules.@@module@@.domain.@@entity@@;
import pbc.modules.@@module@@.dto.response.@@entity@@Response;

public final class @@entity@@Mapper {
  private @@entity@@Mapper() {}

  public static @@entity@@Response response(@@entity@@ item) {
    return new @@entity@@Response(item.id(), @@itemValues@@);
  }
}
