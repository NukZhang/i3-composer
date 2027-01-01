package pbc.infrastructure.security;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpSession;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.List;
import javax.crypto.SecretKeyFactory;
import javax.crypto.spec.PBEKeySpec;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.server.ResponseStatusException;

@RestController
public class SessionController {
  private static final String SUBJECT = SessionController.class.getName();
  private final JdbcTemplate jdbc;

  public SessionController(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  public record Login(String username, String password) {}

  public record Principal(String role, String scope) {}

  private record Account(String hash, Principal principal) {}

  @PostMapping(path = "/api/i3-session/login", consumes = MediaType.APPLICATION_JSON_VALUE)
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void login(@RequestBody Login login, HttpServletRequest request) {
    if (login.username() == null || login.username().isBlank() || login.username().length() > 64
        || login.password() == null || login.password().isEmpty() || login.password().length() > 512) {
      throw forbidden();
    }
    Account account = account(login.username());
    // 同样派生未知账号的密码，避免通过捷径区分数据库是否有该账号。
    byte[] salt = new byte[16];
    byte[] expected = new byte[32];
    if (account != null) {
      String stored = account.hash();
      if (!stored.matches("[0-9a-f]{32}:[0-9a-f]{64}")) {
        throw forbidden();
      }
      salt = HexFormat.of().parseHex(stored.substring(0, 32));
      expected = HexFormat.of().parseHex(stored.substring(33));
    }
    if (!MessageDigest.isEqual(derive(login.password(), salt), expected) || account == null) {
      throw forbidden();
    }
    logout(request);
    request.getSession().setAttribute(SUBJECT, login.username());
  }

  @PostMapping("/api/i3-session/logout")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void logout(HttpServletRequest request) {
    HttpSession session = request.getSession(false);
    if (session != null) {
      session.invalidate();
    }
  }

  @GetMapping({"/api/security/context", "/api/session"})
  SecurityContext context() {
    SecurityContext context = SecurityContextHolder.current();
    if (context == null || context.userId().isBlank()) throw forbidden();
    return context;
  }

  public Principal principal(HttpServletRequest request) {
    SecurityContext context = context();
    // 既有业务只接受单一活动角色，缺失范围时不能把受限角色提升为全量访问。
    if (context.roles().isEmpty() || context.orgScope().isBlank()) throw forbidden();
    return new Principal(context.roles().getFirst(), context.orgScope());
  }

  SecurityContext sessionContext(HttpServletRequest request, String tenant, String trace) {
    HttpSession session = request.getSession(false);
    if (session != null && session.getAttribute(SUBJECT) instanceof String username) {
      Account account = account(username);
      if (account != null) {
        Principal user = account.principal();
        return new SecurityContext(tenant, username, List.of(user.role()), user.scope(), "", "", trace, "session");
      }
    }
    return new SecurityContext(tenant, "", List.of(), "", "", "", trace, "session");
  }

  private Account account(String username) {
    List<Account> matches = jdbc.query("SELECT password_hash, role_code, scope_key FROM pbc_principal WHERE login_name = ?",
        (rs, row) -> new Account(rs.getString(1), new Principal(rs.getString(2), rs.getString(3))), username);
    return matches.isEmpty() ? null : matches.getFirst();
  }

  public static String passwordHash(String password) {
    byte[] salt = new byte[16];
    new SecureRandom().nextBytes(salt);
    return HexFormat.of().formatHex(salt) + ":" + HexFormat.of().formatHex(derive(password, salt));
  }

  private static byte[] derive(String password, byte[] salt) {
    PBEKeySpec key = new PBEKeySpec(password.toCharArray(), salt, 600_000, 256);
    try {
      return SecretKeyFactory.getInstance("PBKDF2WithHmacSHA256").generateSecret(key).getEncoded();
    } catch (GeneralSecurityException failure) {
      throw new IllegalStateException(failure);
    } finally {
      key.clearPassword();
    }
  }

  private static ResponseStatusException forbidden() {
    return new ResponseStatusException(HttpStatus.FORBIDDEN);
  }
}
