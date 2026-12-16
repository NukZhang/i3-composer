package [[.Root]].[[.Module]];

import [[.Root]].common.SessionController;
import jakarta.servlet.http.HttpServletRequest;
import java.util.List;
import java.util.Map;
import org.springframework.http.CacheControl;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController("[[.Module]]Controller")
class ListController {
  private final SessionController sessions;
  private final ListService service;

  ListController(SessionController sessions, ListService service) {
    this.sessions = sessions;
    this.service = service;
  }

  @GetMapping([[java .Route]])
  ResponseEntity<List<Map<String, String>>> list(HttpServletRequest request) {
    return ResponseEntity.ok().cacheControl(CacheControl.noStore()).body(service.list(sessions.principal(request)));
  }
}
