package pbc.modules.@@module@@.service;

import java.util.UUID;
import pbc.infrastructure.security.SessionController.Principal;
import pbc.modules.@@module@@.repository.@@entity@@Repository;
import pbc.modules.@@module@@.dto.request.Create@@entity@@Request;
import pbc.modules.@@module@@.dto.response.@@entity@@Response;
import pbc.modules.@@module@@.mapper.@@entity@@Mapper;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import pbc.modules.@@module@@.domain.*;

@Service
public class @@entity@@CommandService {
  private final @@entity@@Repository repo;

  public @@entity@@CommandService(@@entity@@Repository repo) { this.repo = repo; }

  @Transactional
  public @@entity@@Response create(Create@@entity@@Request input, Principal user) {
    if (!@@entity@@AccessPolicy.canCreate(user.role())) throw new SecurityException();
    var item = new @@entity@@(UUID.randomUUID().toString(), @@values@@);
    repo.insert(item, user.scope());
    return @@entity@@Mapper.response(item);
  }
}
