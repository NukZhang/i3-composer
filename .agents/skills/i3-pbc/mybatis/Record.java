package @@pkg@@;

import com.baomidou.mybatisplus.annotation.*;
import pbc.modules.@@module@@.domain.@@entity@@;

@TableName("@@table@@")
public class @@entity@@Record {
  @TableId(type=IdType.INPUT) public String id;
  @TableField("scope_key") public String scopeKey;
  @TableField("created_at") public java.time.LocalDateTime createdAt;
  @TableField(exist=false) public String scopeName;
  @@properties@@

  @@entity@@ domain() {
    return new @@entity@@(id, @@members@@);
  }
}
