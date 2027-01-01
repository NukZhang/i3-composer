package pbc.infrastructure.security;

import java.util.List;

public record SecurityContext(String tenantId, String userId, List<String> roles, String orgScope,
                              String projectId, String agentId, String traceId, String source) {
  public SecurityContext {
    roles = List.copyOf(roles);
  }
}
