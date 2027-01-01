package pbc.infrastructure.security;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.util.Arrays;
import java.util.UUID;
import org.springframework.web.servlet.AsyncHandlerInterceptor;

public record SecurityContextInterceptor(SessionController sessions, boolean trustGatewayHeaders,
                                         String defaultTenantId) implements AsyncHandlerInterceptor {
  private static String header(HttpServletRequest request, String key, String fallback) {
    String value = request.getHeader(key);
    return value == null || value.isBlank() ? fallback : value.strip();
  }

  @Override
  public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
    SecurityContextHolder.clear();
    String trace = UUID.randomUUID().toString();
    SecurityContext context;
    if (trustGatewayHeaders) {
      trace = header(request, "X-Trace-Id", trace);
      var roles = Arrays.stream(header(request, "X-User-Roles", "").split(","))
          .map(String::strip).filter(s -> !s.isEmpty()).distinct().toList();
      context = new SecurityContext(header(request, "X-Tenant-Id", defaultTenantId),
          header(request, "X-User-Id", ""), roles, header(request, "X-Org-Scope", ""),
          header(request, "X-Project-Id", ""), header(request, "X-Agent-Id", ""), trace, "gateway-header");
    } else {
      context = sessions.sessionContext(request, defaultTenantId, trace);
    }
    response.setHeader("X-Trace-Id", trace);
    SecurityContextHolder.bind(context);
    return true;
  }

  @Override
  public void afterCompletion(HttpServletRequest request, HttpServletResponse response, Object handler, Exception error) {
    SecurityContextHolder.clear();
  }

  @Override
  public void afterConcurrentHandlingStarted(HttpServletRequest request, HttpServletResponse response, Object handler) {
    SecurityContextHolder.clear();
  }
}
