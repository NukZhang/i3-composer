package @@pkg@@;

import java.util.List;
import com.baomidou.mybatisplus.core.mapper.BaseMapper;
import org.apache.ibatis.annotations.*;

@Mapper
public interface @@entity@@SqlMapper extends BaseMapper<@@entity@@Record> {
  record Totals(long count, long amount) {}
  Totals totals(@Param("scope") String scope, @Param("q") String q);
  List<@@entity@@Record> page(@Param("scope") String scope, @Param("q") String q,
      @Param("sort") String sort, @Param("desc") boolean desc,
      @Param("size") int size, @Param("offset") long offset);
  @@entity@@Record detail(@Param("scope") String scope, @Param("id") String id);
}
