package @@package@@.repository;

import java.util.List;
import org.apache.ibatis.annotations.*;

@Mapper
public interface @@type@@Repository {
  List<@@java@@> values(@Param("id") String id);
  int save(@Param("id") String id, @Param("value") @@java@@ value, @Param("key") String key);
}
