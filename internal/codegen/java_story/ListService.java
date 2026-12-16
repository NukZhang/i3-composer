package [[.Root]].[[.Module]];

import [[.Root]].common.SessionController.Principal;
import java.util.List;
import java.util.Map;
import org.springframework.http.HttpStatus;
import org.springframework.stereotype.Service;
import org.springframework.web.server.ResponseStatusException;

@Service("[[.Module]]Service")
class ListService {
  private final ListRepository repository;

  ListService(ListRepository repository) {
    this.repository = repository;
  }

  List<Map<String, String>> list(Principal caller) {
    return switch (caller.role()) {
[[range $role, $scope := .Roles]][[if eq $scope "all"]]      case [[java $role]] -> repository.all();
[[else if ne $scope "deny"]]      case [[java $role]] -> caller.scope().isBlank() ? List.of() : repository.scoped([[java $scope]], caller.scope());
[[end]][[end]]      default -> throw new ResponseStatusException(HttpStatus.FORBIDDEN);
    };
  }
}
