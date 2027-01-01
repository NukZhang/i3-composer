package pbc.infrastructure.security;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Configuration;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

@Configuration(proxyBeanMethods = false)
public class SecurityWebConfig implements WebMvcConfigurer {
  private final SecurityContextInterceptor interceptor;

  public SecurityWebConfig(SessionController sessions,
      @Value("${ginloop.security.trust-gateway-headers:false}") boolean trust,
      @Value("${ginloop.security.default-tenant-id:default}") String tenant) {
    interceptor = new SecurityContextInterceptor(sessions, trust, tenant);
  }

  @Override
  public void addInterceptors(InterceptorRegistry registry) {
    registry.addInterceptor(interceptor).addPathPatterns("/api/**");
  }
}
