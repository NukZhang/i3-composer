package pbc.modules.@@module@@.domain;

import java.util.List;

public final class @@entity@@AccessPolicy {
  private @@entity@@AccessPolicy() {}

  public static boolean canSeeAll(String role) {
    return switch (role) {
      @@roles@@
      default -> throw new SecurityException("未授权角色");
    };
  }

  public static boolean canCreate(String role) {
    return List.<String>of(@@writers@@).contains(role);
  }
}
