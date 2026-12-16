package pbc.modules.project.controller;

import jakarta.servlet.http.HttpServletRequest;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.web.bind.annotation.*;
import pbc.infrastructure.security.SessionController;
import pbc.modules.project.service.ApprovalService;

@RestController
@ConditionalOnProperty(name="oa.enabled",havingValue="true")
@RequestMapping("/api/projects/{id}/approval")
record ApprovalController(ApprovalService approval,SessionController sessions) {
  @GetMapping
  ApprovalService.View status(@PathVariable String id,HttpServletRequest request) {
    return approval.read(sessions.principal(request),id,false);
  }
  @PostMapping(consumes="application/json")
  ApprovalService.View submit(@PathVariable String id,HttpServletRequest request) {
    return approval.read(sessions.principal(request),id,true);
  }
}
