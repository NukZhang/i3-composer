#!/usr/bin/env bash
set -euo pipefail

out=$(cd "${1:?传入本轮 JAR 与证据目录}" && pwd -P)
here=$(cd "$(dirname "$0")" && pwd -P)
java=${IL2GM8_JAVA_IMAGE:-i3-ci-repo-exact:app}
browser=${IL2GM8_BROWSER_IMAGE:-i3-ci-repo-local:e2e}
mysql=${IL2GM8_MYSQL_IMAGE:-mysql:8.4.13}
scope="il2gm8-local-$(uuidgen | tr A-Z a-z)"
ids=()
browser_fonts=()
font_copy=""
net=$(docker network create --internal --label "i3.test=$scope" "$scope")
cleanup() {
  local status=$?
  set +e
  for id in "${ids[@]}"; do
    docker logs "$id" > "$out/container-${id:0:12}.log" 2>&1
    docker rm -f -v "$id" >/dev/null
  done
  docker network rm "$net" >/dev/null
  if [[ -n "$font_copy" ]]; then rm -f "$font_copy"; fi
  {
    docker ps -a --filter "label=i3.test=$scope" --format '{{.Names}}'
    docker network ls --filter "label=i3.test=$scope" --format '{{.Name}}'
  } > "$out/runtime-residue.txt"
  if [[ -s "$out/runtime-residue.txt" ]]; then return 1; fi
  return "$status"
}
trap cleanup EXIT

font=${IL2GM8_CJK_FONT:-/System/Library/Fonts/STHeiti Medium.ttc}
if [[ -f "$font" ]]; then
  font_copy=$(mktemp "$out/il2gm8-font.XXXXXXXX")
  cp "$font" "$font_copy"
  chmod 644 "$font_copy"
  browser_fonts=(-v "$font_copy:/usr/local/share/fonts/il2gm8-font.ttc:ro")
fi

mysql_id=$(docker run -d --pull=never --label "i3.test=$scope" --network "$net" --network-alias db \
  -e MYSQL_ROOT_PASSWORD=il2gm8-db-only "$mysql")
ids+=("$mysql_id")
database() { docker exec -i -e MYSQL_PWD=il2gm8-db-only "$mysql_id" mysql -h127.0.0.1 -uroot --default-character-set=utf8mb4 -B "$@"; }
ready=false
for ((i=0; i<45; i++)); do
  if database -e 'SELECT 1' >/dev/null 2>&1; then ready=true; break; fi
  sleep 1
done
[[ "$ready" = true ]]

database -e "CREATE USER 'fixture'@'%' IDENTIFIED BY 'il2gm8-fixture-db';"
for app in projects instruments project-role-change same-pbc-addition; do
  db=${app//-/_}
  database -e "CREATE DATABASE ${db} CHARACTER SET utf8mb4; GRANT ALL ON ${db}.* TO 'fixture'@'%';"
  id=$(docker run -d --pull=never --label "i3.test=$scope" --network "$net" --network-alias "$app" \
    -e ADDR=0.0.0.0:8080 -e 'DM_DRIVER_CLASS_NAME=com.mysql.cj.jdbc.Driver' \
    -e "DM_JDBC_URL=jdbc:mysql://db:3306/${db}?allowPublicKeyRetrieval=true&useSSL=false" \
    -e DM_USERNAME=fixture -e DM_PASSWORD=il2gm8-fixture-db --entrypoint java \
    -v "$out/$app.jar:/run/story.jar:ro" "$java" -jar /run/story.jar)
  ids+=("$id")
done

hash=$(python3 -c 'import hashlib; salt = bytes(range(16)); print(salt.hex()+":"+hashlib.pbkdf2_hmac("sha256",b"il2gm8-synthetic-local",salt,600000).hex())')
for app in projects instruments project-role-change same-pbc-addition; do
  db=${app//-/_}
  ready=false
  for ((i=0; i<45; i++)); do
    if database "$db" -e 'SELECT * FROM story_principal LIMIT 0' >/dev/null 2>&1; then ready=true; break; fi
    sleep 1
  done
  [[ "$ready" = true ]]
  viewer=甲
  if [[ "$app" = instruments ]]; then viewer=B; fi
  database "$db" -e "INSERT INTO story_principal VALUES ('admin','$hash','ADMIN','any'),('coordinator','$hash','COORDINATOR','A'),('viewer','$hash','VIEWER','$viewer'),('unassigned','$hash','UNASSIGNED','A'),('empty','$hash','COORDINATOR','no-records'),('lowercase-scope','$hash','COORDINATOR','a');"
  if [[ "$app" != instruments ]]; then
    database "$db" -e "INSERT INTO project VALUES ('P1','合成项目甲','B','甲','有效','方案','A'),('P2','合成项目乙','A','乙','有效','构建','B');"
  fi
  if [[ "$app" = instruments || "$app" = same-pbc-addition ]]; then
    database "$db" -e "INSERT INTO lab_instrument VALUES ('L1','合成光谱仪','B','2026-12-01','A'),('L2','合成测压计','A','2026-12-02','B');"
  fi
  if [[ "$app" = same-pbc-addition ]]; then
    database "$db" -e "INSERT INTO approved_capital VALUES ('OWNED-1');"
  fi
  database "$db" -e 'SHOW TABLES; SELECT version, description FROM sys_schema_migration ORDER BY version' > "$out/$app-sql.txt"
done

legacy=false
if [[ -f "$out/legacy-before.jar" && -f "$out/legacy-cleaned.jar" && -f "$out/legacy-protected.jar" ]]; then
  legacy=true
  for app in legacy-before legacy-cleaned legacy-protected; do
    id=$(docker run -d --pull=never --label "i3.test=$scope" --network "$net" --network-alias "$app" \
      -e ADDR=0.0.0.0:8080 -e I3_SPEC_DATA_DIR=/tmp/il2gm8-data --entrypoint java \
      -v "$out/$app.jar:/run/story.jar:ro" "$java" -jar /run/story.jar)
    ids+=("$id")
  done
fi

docker run --rm --pull=never --label "i3.test=$scope" --network "$net" --entrypoint /bin/sh ${browser_fonts[@]+"${browser_fonts[@]}"} \
  -e NODE_PATH=/tmp/regression/node_modules -e "IL2GM8_BROWSER_LEGACY=$legacy" -v "$here/browser.cjs:/il2gm8-browser.cjs:ro" -v "$out:/evidence" \
  "$browser" -ec 'fc-cache /usr/local/share/fonts; node /il2gm8-browser.cjs' | tee "$out/browser.log"
