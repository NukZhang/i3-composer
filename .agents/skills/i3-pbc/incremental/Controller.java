package @@package@@.controller;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.validation.Valid;
import jakarta.validation.constraints.*;
import org.springframework.web.bind.annotation.*;
import pbc.infrastructure.security.SessionController;
import @@package@@.service.@@type@@Service;

@RestController
@RequestMapping("@@path@@")
public record @@type@@Controller(SessionController sessions, @@type@@Service service) {
  public record Input(@@constraint@@ @@java@@ value) {}

  @GetMapping
  public @@type@@Service.Result read(@PathVariable String id, HttpServletRequest request) {
    return service.read(id, sessions.principal(request));
  }

  @PostMapping(consumes="application/json")
  public @@type@@Service.Result save(@PathVariable String id, @Valid @RequestBody Input body,
                                    HttpServletRequest request) {
    return service.save(id, body.value(), sessions.principal(request));
  }
}
