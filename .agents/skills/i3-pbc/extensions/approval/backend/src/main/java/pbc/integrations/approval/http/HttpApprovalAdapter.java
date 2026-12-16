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


@org.springframework.stereotype.Component
@ConditionalOnProperty(name="oa.enabled",havingValue="true")
class HttpApprovalAdapter implements ApprovalPort {
  private final RestClient client;


  HttpApprovalAdapter(@Value("${oa.url}") String url,@Value("${oa.token}") String token) {
    if (token.length()<32 || !(url.startsWith("https://") || url.equals("http://oa:8090")))
      throw new IllegalArgumentException("检查 OA 地址和凭据");
    var factory = new SimpleClientHttpRequestFactory();
    factory.setConnectTimeout(2000);
    factory.setReadTimeout(5000);
    String bearer = "Bearer "+token;
    client = RestClient.builder().baseUrl(url).requestFactory(factory)
        .defaultHeader("Authorization",bearer).build();
  }

  public void submit(String id,String project,String name) {
    try {
      var response = client.post().uri("/requests").header("Idempotency-Key",id)
          .body(Map.of("requestId",id,"projectId",project,"subject",name))
          .retrieve().toBodilessEntity();
      if (response.getStatusCode().value()!=202) throw new ResponseStatusException(HttpStatus.BAD_GATEWAY);
    } catch (RestClientException ex) {
      throw new ResponseStatusException(HttpStatus.BAD_GATEWAY);
    }
  }

}
