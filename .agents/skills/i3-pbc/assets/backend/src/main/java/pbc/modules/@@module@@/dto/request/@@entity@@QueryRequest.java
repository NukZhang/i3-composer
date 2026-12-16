package pbc.modules.@@module@@.dto.request;

public record @@entity@@QueryRequest(String q, int page, int size, String sort, boolean desc) {
  public @@entity@@QueryRequest {
    if (page < 1 || size < 1 || size > 100 || q == null || q.length() > 100) {
      throw new IllegalArgumentException("分页或关键词超出限制");
    }
  }
}
