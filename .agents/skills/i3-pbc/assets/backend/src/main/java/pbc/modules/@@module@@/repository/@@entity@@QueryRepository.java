package pbc.modules.@@module@@.repository;

import java.util.List;
import java.util.Optional;
import pbc.modules.@@module@@.domain.@@entity@@;

public interface @@entity@@QueryRepository {
  record Row(@@entity@@ item, String scopeName) {}
  record Page(List<Row> rows, long total, Long sum) {}
  Page search(String scope, String q, int page, int size, String sort, boolean desc);
  Optional<@@entity@@> find(String scope, String id);
}
