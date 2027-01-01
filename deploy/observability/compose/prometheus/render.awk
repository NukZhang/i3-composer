# 仅接受受限字符集，防止环境变量注入 YAML。未配置的可选采集点不创建目标。
/@GINLOOP_/ {
  key = $2
  sub(/^@/, "", key)
  if (ENVIRON[key] !~ /^[a-zA-Z0-9_.-]+$/) exit 1
  print "    " $1 " \"" ENVIRON[key] "\""
  next
}
/^  # @/ {
  url = ENVIRON[substr($2, 2)]
  if (url == "") next
  if (url !~ /^https?:\/\/[a-zA-Z0-9_.:-]+(\/[a-zA-Z0-9_.%\/-]*)?$/) exit 1
  scheme = substr(url,1,index(url,":")-1)
  sub(/^https?:\/\//,"",url)
  host = url
  sub(/\/.*/,"",host)
  path = substr(url,length(host)+1)
  print "  - job_name: " $3
  print "    scheme: " scheme
  print "    metrics_path: " (path == "" ? "/metrics" : path)
  print "    static_configs: [{targets: [\"" host "\"]}]"
  next
}
{print}
