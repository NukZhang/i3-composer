package pbc.infrastructure.security;

public final class SecurityContextHolder {
  private static final ThreadLocal<SecurityContext> CURRENT = new ThreadLocal<>();

  private SecurityContextHolder() {}
  public static SecurityContext current() { return CURRENT.get(); }
  static void bind(SecurityContext context) { CURRENT.set(context); }
  public static void clear() { CURRENT.remove(); }
}
