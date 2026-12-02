# 执行环境验证

开发前用 DSH 0.2.2-rc.5 和方舟 Agent Plan 验证了 Go 文件读写及真实测试。ARM64 Alpine 启动 Bash 失败，Debian 和 GNU 原生绑定实测完整通过。Docker 默认禁止创建 Bubblewrap 命名空间，DSH 的 Landlock 备选实测有效。
