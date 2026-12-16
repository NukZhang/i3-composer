package [[.Root]].common;

import jakarta.servlet.http.HttpServletRequest;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.time.Clock;
import java.time.Duration;
import java.util.Base64;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import javax.crypto.Mac;
import javax.crypto.SecretKeyFactory;
import javax.crypto.spec.PBEKeySpec;
import javax.crypto.spec.SecretKeySpec;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.DependsOn;
import org.springframework.http.CacheControl;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.server.ResponseStatusException;

@RestController
@DependsOn("schemaMigrationRunner")
public class SessionController {
  private static final Duration SESSION_AGE = Duration.ofMinutes(30);
  private static final Base64.Encoder ENCODE = Base64.getUrlEncoder().withoutPadding();
  private static final Base64.Decoder DECODE = Base64.getUrlDecoder();
  private final JdbcTemplate jdbc;
  private final Clock clock;
  // 签名凭据只对本次应用进程有效，独立 PBC 及重新启动后的应用不共享会话。
  private final byte[] key = new byte[32];

  public SessionController(JdbcTemplate jdbc, Clock clock) {
    this.jdbc = jdbc;
    this.clock = clock;
    new SecureRandom().nextBytes(key);
  }

  record Login(String username, String password) {}

  public record Principal(String role, String scope) {}

  private record Account(String username, String hash, Principal principal) {}
  private record Session(String username, Principal principal) {}

  @PostMapping(path = [[java .Auth.Login]], consumes = MediaType.APPLICATION_JSON_VALUE)
  ResponseEntity<Map<String, Object>> login(@RequestBody Login login) {
    if (login.username() == null || login.username().isBlank() || login.username().length() > 64
        || login.password() == null || login.password().isEmpty() || login.password().length() > 512) {
      throw unauthorized();
    }
    Account account = account(login.username());
    byte[] salt = new byte[16];
    byte[] expected = new byte[32];
    if (account != null && account.hash().matches("[0-9a-f]{32}:[0-9a-f]{64}")) {
      salt = HexFormat.of().parseHex(account.hash().substring(0, 32));
      expected = HexFormat.of().parseHex(account.hash().substring(33));
    }
    if (!MessageDigest.isEqual(derive(login.password(), salt), expected) || account == null) {
      throw unauthorized();
    }
    long expiry = clock.instant().plus(SESSION_AGE).getEpochSecond();
    String payload = ENCODE.encodeToString(account.username().getBytes(StandardCharsets.UTF_8)) + "." + expiry;
    return ResponseEntity.ok().cacheControl(CacheControl.noStore())
        .body(Map.of("token", payload + "." + ENCODE.encodeToString(mac(payload)), "expiresAt", expiry));
  }

  @GetMapping([[java .Auth.Me]])
  ResponseEntity<Map<String, String>> me(HttpServletRequest request) {
    Session current = session(request);
    return ResponseEntity.ok().cacheControl(CacheControl.noStore())
        .body(Map.of("username", current.username(), "role", current.principal().role()));
  }

  public Principal principal(HttpServletRequest request) {
    return session(request).principal();
  }

  private Session session(HttpServletRequest request) {
    String header = request.getHeader("Authorization");
    if (header == null || header.length() > 512 || !header.regionMatches(true, 0, "Bearer ", 0, 7)) {
      throw unauthorized();
    }
    String[] parts = header.substring(7).split("\\.", -1);
    if (parts.length != 3) {
      throw unauthorized();
    }
    String username;
    try {
      if (!MessageDigest.isEqual(mac(parts[0] + "." + parts[1]), DECODE.decode(parts[2]))
          || clock.instant().getEpochSecond() >= Long.parseLong(parts[1])) {
        throw unauthorized();
      }
      username = new String(DECODE.decode(parts[0]), StandardCharsets.UTF_8);
    } catch (IllegalArgumentException invalid) {
      throw unauthorized();
    }
    Account account = account(username);
    if (account == null) {
      throw unauthorized();
    }
    return new Session(account.username(), account.principal());
  }

  private byte[] mac(String payload) {
    try {
      Mac hmac = Mac.getInstance("HmacSHA256");
      hmac.init(new SecretKeySpec(key, "HmacSHA256"));
      return hmac.doFinal(payload.getBytes(StandardCharsets.US_ASCII));
    } catch (GeneralSecurityException failure) {
      throw new IllegalStateException(failure);
    }
  }

  private Account account(String username) {
    List<Account> matches = jdbc.query("SELECT login_name, password_hash, role_code, scope_key FROM story_principal WHERE login_name = ?",
        (rs, row) -> new Account(rs.getString(1), rs.getString(2), new Principal(rs.getString(3), rs.getString(4))), username);
    return matches.isEmpty() ? null : matches.getFirst();
  }

[[.PasswordHelpers]]  private static ResponseStatusException unauthorized() {
    return new ResponseStatusException(HttpStatus.UNAUTHORIZED);
  }
}

@Configuration(proxyBeanMethods = false)
class StorySessionConfiguration {
  @Bean
  Clock storySessionClock() {
    return Clock.systemUTC();
  }
}
