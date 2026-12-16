package pbc.modules.project.service;

import org.springframework.stereotype.Service;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.http.HttpStatus;
import org.springframework.web.server.ResponseStatusException;
import pbc.infrastructure.security.SessionController.Principal;
import pbc.modules.project.api.ProjectFacade;
import pbc.modules.project.port.ApprovalPort;
import pbc.modules.project.repository.jdbc.ApprovalStore;

@Service
@ConditionalOnProperty(name="oa.enabled",havingValue="true")
public record ApprovalService(ApprovalStore store, ApprovalPort port, ProjectFacade projects) {
  public record View(String requestId,String status) {}

  public View read(Principal user, String project, boolean submit) {
    if (submit && !projects.canCreate(user)) throw new SecurityException();
    var item = projects.detail(user,project);
    if (submit) {
      var entry = store.find(item.id()).orElseGet(() -> store.reserve(item.id()));
      if ("SENDING".equals(entry.status())) {
        port.submit(entry.requestId(), item.id(), item.name());
        store.sent(entry.requestId());
      }
    }
    return store.find(item.id()).map(e -> new View(e.requestId(),e.status())).orElse(new View(null,"NEW"));
  }

  public void decide(String id,String status) {
    if (!"APPROVED".equals(status) && !"REJECTED".equals(status)) throw new IllegalArgumentException();
    if (!status.equals(store.finish(id,status))) throw new ResponseStatusException(HttpStatus.CONFLICT);
  }
}
