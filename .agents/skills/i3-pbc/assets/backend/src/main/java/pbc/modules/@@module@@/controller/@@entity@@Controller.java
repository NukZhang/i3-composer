package pbc.modules.@@module@@.controller;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.validation.Valid;
import org.springframework.http.*;
import org.springframework.web.bind.annotation.*;
import pbc.infrastructure.security.SessionController;
import pbc.modules.@@module@@.api.@@entity@@Facade;
import pbc.modules.@@module@@.dto.request.@@entity@@QueryRequest;
import pbc.modules.@@module@@.dto.response.*;
@@write@@
import pbc.modules.@@module@@.dto.request.Create@@entity@@Request;
import pbc.modules.@@module@@.service.@@entity@@CommandService;
@@end@@

@RestController
@RequestMapping("/api/@@slug@@")
record @@entity@@Controller(SessionController sessions,
@@write@@
    @@entity@@CommandService commands,
@@end@@
    @@entity@@Facade queries) {
  @GetMapping
  ResponseEntity<@@entity@@PageResponse> list(HttpServletRequest request,
      @RequestParam(defaultValue="") String q, @RequestParam(defaultValue="1") int page,
      @RequestParam(defaultValue="10") int size, @RequestParam(defaultValue="id") String sort,
      @RequestParam(defaultValue="false") boolean desc) {
    var user = sessions.principal(request);
    return ResponseEntity.ok().cacheControl(CacheControl.noStore())
        .header("X-Can-Create", String.valueOf(queries.canCreate(user)))
        .body(queries.search(user, new @@entity@@QueryRequest(q,page,size,sort,desc)));
  }

  @GetMapping("/{id}")
  ResponseEntity<@@entity@@Response> detail(@PathVariable String id, HttpServletRequest request) {
    var user = sessions.principal(request);
    return ResponseEntity.ok().cacheControl(CacheControl.noStore()).body(queries.detail(user,id));
  }
@@write@@
@@unique@@
  @ExceptionHandler(org.springframework.dao.DuplicateKeyException.class)
  @ResponseStatus(HttpStatus.CONFLICT)
  void duplicateKey() {}

@@endunique@@
  @PostMapping(consumes=MediaType.APPLICATION_JSON_VALUE)
  @ResponseStatus(HttpStatus.CREATED)
  @@entity@@Response create(@Valid @RequestBody Create@@entity@@Request input, HttpServletRequest request) {
    var user = sessions.principal(request);
    return commands.create(input, user);
  }
@@end@@
}
