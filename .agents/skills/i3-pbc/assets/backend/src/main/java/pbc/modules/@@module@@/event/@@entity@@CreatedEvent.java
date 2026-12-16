package pbc.modules.@@module@@.event;

import java.util.UUID;

public record @@entity@@CreatedEvent(String eventId, String id) {
  public static @@entity@@CreatedEvent forId(String id) {
    return new @@entity@@CreatedEvent(UUID.randomUUID().toString(), id);
  }
}
