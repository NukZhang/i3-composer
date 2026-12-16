package pbc.infrastructure.messaging;

import pbc.infrastructure.dapr.Dapr;
import org.slf4j.LoggerFactory;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

@Component
@ConditionalOnProperty(name="pbc.dispatch", matchIfMissing=true)
public record Outbox(JdbcTemplate db, Dapr dapr) {
  // 只在发布成功后删除。崩溃或并行派发可导致重复，消费方按 eventId 去重。
  @Scheduled(fixedDelay=3000)
  public void flush() {
    for (var row : db.queryForList("SELECT event_id, entity_id FROM pbc_outbox LIMIT 50")) {
      String key = (String) row.get("event_id");
      try {
        dapr.publish(key, (String) row.get("entity_id"));
        db.update("DELETE FROM pbc_outbox WHERE event_id=?", key);
      } catch (RuntimeException e) {
        LoggerFactory.getLogger(Outbox.class).warn("事件 {} 待重试", key);
        return;
      }
    }
  }
}
