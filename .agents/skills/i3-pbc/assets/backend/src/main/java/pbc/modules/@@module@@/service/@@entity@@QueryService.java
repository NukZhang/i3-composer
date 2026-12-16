package pbc.modules.@@module@@.service;

import java.nio.charset.StandardCharsets;
import java.util.*;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.*;
import org.springframework.web.client.RestClientException;
import pbc.infrastructure.dapr.Dapr;
import pbc.infrastructure.security.SessionController.Principal;
import pbc.modules.@@module@@.api.@@entity@@Facade;
import pbc.modules.@@module@@.domain.*;
import pbc.modules.@@module@@.dto.request.@@entity@@QueryRequest;
import pbc.modules.@@module@@.dto.response.*;
import pbc.modules.@@module@@.mapper.@@entity@@Mapper;
import pbc.modules.@@module@@.repository.@@entity@@QueryRepository;

@Service
public class @@entity@@QueryService implements @@entity@@Facade {
  private final @@entity@@QueryRepository repo;
  private final Dapr dapr;

  public @@entity@@QueryService(@@entity@@QueryRepository repo, Dapr dapr) {
    this.repo = repo;
    this.dapr = dapr;
  }

  public boolean canCreate(Principal user) {
    return @@entity@@AccessPolicy.canCreate(user.role());
  }

  private String scopeOf(Principal user) {
    return @@entity@@AccessPolicy.canSeeAll(user.role()) ? null : user.scope();
  }

  @Transactional(readOnly=true, isolation=Isolation.REPEATABLE_READ)
  public @@entity@@PageResponse search(Principal user, @@entity@@QueryRequest query) {
    var result = repo.search(scopeOf(user), query.q().strip(), query.page(), query.size(), query.sort(), query.desc());
    return new @@entity@@PageResponse(result.rows().stream()
        .map(row -> new @@entity@@PageResponse.Row(@@entity@@Mapper.response(row.item()), row.scopeName()))
        .toList(), result.total(), result.sum());
  }

  public @@entity@@Response detail(Principal user, String id) {
    String scope = scopeOf(user);
    // 此模板仅支持新增。若引入转移或撤权，须先实现失效策略或取消详情缓存。
    String key = "@@slug@@-@@hash@@-" + (scope == null ? "all" :
        HexFormat.of().formatHex(scope.getBytes(StandardCharsets.UTF_8))) + "-"
        + HexFormat.of().formatHex(id.getBytes(StandardCharsets.UTF_8));
    var log = LoggerFactory.getLogger(getClass());
    try {
      var hit = dapr.read(key, @@entity@@Response.class);
      if (hit != null) return hit;
    } catch (RestClientException ex) { log.warn("详情缓存不可用，回源查询"); }
    var item = repo.find(scope,id).map(@@entity@@Mapper::response).orElseThrow();
    try { dapr.cache(key,item); }
    catch (RestClientException ex) { log.warn("详情缓存写入失败"); }
    return item;
  }
}
