package pbc.modules.@@module@@.api;

import pbc.infrastructure.security.SessionController.Principal;
import pbc.modules.@@module@@.dto.request.@@entity@@QueryRequest;
import pbc.modules.@@module@@.dto.response.*;

// 跨模块查询只接受服务端已验证的主体，保留业务侧的授权判断。
public interface @@entity@@Facade {
  boolean canCreate(Principal user);
  @@entity@@PageResponse search(Principal user, @@entity@@QueryRequest query);
  @@entity@@Response detail(Principal user, String id);
}
