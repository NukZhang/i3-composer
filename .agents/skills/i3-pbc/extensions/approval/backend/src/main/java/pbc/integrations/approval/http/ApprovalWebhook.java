package pbc.integrations.approval.http;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Map;
import java.util.UUID;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.http.HttpStatus;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.client.*;
import org.springframework.web.server.ResponseStatusException;
import pbc.modules.project.port.ApprovalPort;
import pbc.modules.project.service.ApprovalService;

@RestController
@ConditionalOnProperty(name="oa.enabled",havingValue="true")
record ApprovalWebhook(ApprovalService service,@Value("${oa.token}") String token) {
  record Decision(UUID requestId,String status) {}
  @PostMapping("/webhooks/approval")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void receive(@RequestHeader(value="Authorization",defaultValue="") String auth,
      @RequestBody Decision input) {
    if (!MessageDigest.isEqual(("Bearer "+token).getBytes(StandardCharsets.UTF_8),auth.getBytes(StandardCharsets.UTF_8)))
      throw new SecurityException();
    if (input.requestId()==null) throw new IllegalArgumentException();
    service.decide(input.requestId().toString(),input.status());
  }
}
