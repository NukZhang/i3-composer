package pbc.infrastructure.dapr;

import java.net.http.HttpClient;
import java.time.Duration;
import java.util.Map;
import java.util.List;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.client.JdkClientHttpRequestFactory;
import org.springframework.stereotype.Component;
import org.springframework.web.client.RestClient;

@Component
public class Dapr {
  private final RestClient http;
  private final String state;
  private final String topic;

  Dapr(@Value("${dapr.endpoint}") String endpoint, @Value("${dapr.store}") String store,
       @Value("${dapr.pubsub}") String pubsub, @Value("${DAPR_API_TOKEN:}") String token) {
    var client = HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(1)).build();
    var factory = new JdkClientHttpRequestFactory(client);
    factory.setReadTimeout(Duration.ofSeconds(2));
    var builder = RestClient.builder().baseUrl(endpoint).requestFactory(factory);
    if (!token.isBlank()) builder.defaultHeader("dapr-api-token", token);
    http = builder.build();
    state = "/v1.0/state/" + store;
    topic = "/v1.0/publish/" + pubsub + "/@@slug@@.created";
  }

  public <T> T read(String key, Class<T> type) {
    return http.get().uri(state + "/{key}", key).retrieve().body(type);
  }

  public void cache(String key, Object rows) {
    http.post().uri(state).body(List.of(Map.of("key", key, "value", rows,
        "metadata", Map.of("ttlInSeconds", "30")))).retrieve().toBodilessEntity();
  }
@@write@@
  public void publish(String eventId, String id) {
    http.post().uri(topic).body(Map.of("eventId", eventId, "id", id))
        .retrieve().toBodilessEntity();
  }
@@end@@
}
