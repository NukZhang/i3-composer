package pbc.modules.project.port;

public interface ApprovalPort {
  void submit(String requestId, String projectId, String name);
}
