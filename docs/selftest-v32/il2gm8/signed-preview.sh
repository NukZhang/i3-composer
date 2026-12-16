#!/usr/bin/env bash
set -euo pipefail

root=$(cd "${1:?传入已构建合成 JAR 和 bff.test 的临时目录}" && pwd -P)
here=$(cd "$(dirname "$0")" && pwd -P)
java=${IL2GM8_JAVA_IMAGE:-i3-ci-repo-exact:app}
mysql=${IL2GM8_MYSQL_IMAGE:-mysql:8.4.13}
browser=${IL2GM8_BROWSER_IMAGE:-i3-ci-repo-local:e2e}
scope="il2gm8-signed-$(uuidgen | tr A-Z a-z)"
net=$(docker network create --internal --label "i3.test=$scope" "$scope")
browser_fonts=()
font_copy=""
db=""
app=""
cleanup() {
  local status=$?
  set +e
  if [[ -n "$font_copy" ]]; then rm -f "$font_copy"; fi
  if [[ -n "$app" ]]; then docker rm -f -v "$app" >/dev/null; fi
  if [[ -n "$db" ]]; then docker rm -f -v "$db" >/dev/null; fi
  docker network rm "$net" >/dev/null
  {
    docker ps -a --filter "label=i3.test=$scope" --format '{{.Names}}'
    docker network ls --filter "label=i3.test=$scope" --format '{{.Name}}'
  } > "$root/signed-preview-residue.txt"
  if [[ -s "$root/signed-preview-residue.txt" ]]; then return 1; fi
  return "$status"
}
trap cleanup EXIT
font=${IL2GM8_CJK_FONT:-/System/Library/Fonts/STHeiti Medium.ttc}
if [[ -f "$font" ]]; then
  font_copy=$(mktemp "$root/il2gm8-font.XXXXXXXX")
  cp "$font" "$font_copy"
  chmod 644 "$font_copy"
  browser_fonts=(-v "$font_copy:/usr/local/share/fonts/il2gm8-font.ttc:ro")
fi

root_password=$(openssl rand -hex 18)
db_password=$(openssl rand -hex 18)
password=$(openssl rand -hex 18)
db=$(docker run -d --pull=never --label "i3.test=$scope" --network "$net" --network-alias db \
  -e "MYSQL_ROOT_PASSWORD=$root_password" "$mysql")
query() { docker exec -i -e "MYSQL_PWD=$root_password" "$db" mysql -h127.0.0.1 -uroot --default-character-set=utf8mb4 -B "$@"; }
ready=false
for ((i=0; i<45; i++)); do
  if query -e 'SELECT 1' >/dev/null 2>&1; then ready=true; break; fi
  sleep 1
done
[[ "$ready" = true ]]
query -e "CREATE DATABASE il2gm8_followup CHARACTER SET utf8mb4; CREATE USER 'fixture'@'%' IDENTIFIED BY '$db_password'; GRANT ALL ON il2gm8_followup.* TO 'fixture'@'%';"
target=signed-project
if [[ "${IL2GM8_ORIGINAL:-}" == 1 ]]; then
  target=original
  mkdir -p "$root/out/original"
  unzip -oqj "$root/out/original.jar" 'BOOT-INF/classes/db/migration/common/*.sql' -d "$root/out/original"
  migrations="$root/out/original"
else
  migrations="$root/out/signed-project/backend/src/main/resources/db/migration/common"
fi
for schema in "$migrations/"*.sql; do
  query il2gm8_followup < "$schema"
done
hash=$(FIXTURE_PASSWORD="$password" python3 -c 'import hashlib,os; s=os.urandom(16); print(s.hex()+":"+hashlib.pbkdf2_hmac("sha256",os.environ["FIXTURE_PASSWORD"].encode(),s,600000).hex())')
query il2gm8_followup -e "INSERT INTO story_principal VALUES ('qa-R-01','$hash','R-01','A'),('qa-R-02','$hash','R-02','B'),('qa-R-03','$hash','R-03','C');"
if [[ "$target" == original ]]; then
  for n in 1 2 3 4 5 6; do
    query il2gm8_followup -e "INSERT INTO project (application_id,project_name,department,owner,initiator,status,submitted_at) VALUES ('P$n','合成项目$n','部门$n','负责人$n','发起人$n','待评审','2026-12-01 09:00:0$n');"
  done
else
  query il2gm8_followup -e "INSERT INTO project VALUES ('P1','合成项目甲','B','甲','有效','方案','A'),('P2','合成项目乙','A','乙','有效','构建','B');"
fi
query il2gm8_followup -e 'SHOW TABLES; SELECT COUNT(*) AS fixture_row_count FROM project;'

dsn='jdbc:mysql://db:3306/il2gm8_followup?allowPublicKeyRetrieval=true&useSSL=false'
if [[ "$target" == signed-project ]]; then
docker run --rm --pull=never --label "i3.test=$scope" --network "$net" --entrypoint /bin/sh \
  -v "$root:/evidence:ro" -e IL2GM8_SIGNED_JAR=/evidence/out/signed-project.jar \
  -e "IL2GM8_SIGNED_PASSWORD=$password" -e "DM_PASSWORD=$db_password" -e DM_USERNAME=fixture \
  -e "DM_JDBC_URL=$dsn" \
  "$java" -ec '/evidence/bff.test -test.run ^TestIL2GM8SignedPreviewRealJar$ -test.v -test.timeout 90s'

fi
app=$(docker run -d --pull=never --label "i3.test=$scope" --network "$net" --network-alias signed-story \
  -e ADDR=0.0.0.0:8080 -e DM_DRIVER_CLASS_NAME=com.mysql.cj.jdbc.Driver -e "DM_JDBC_URL=$dsn" \
  -e DM_USERNAME=fixture -e "DM_PASSWORD=$db_password" --entrypoint java \
  -v "$root/out/$target.jar:/run/story.jar:ro" "$java" -jar /run/story.jar)
check_page() {
  docker run --rm --pull=never --label "i3.test=$scope" --network "$net" --entrypoint /bin/sh ${browser_fonts[@]+"${browser_fonts[@]}"} \
    -e "IL2GM8_TARGET=$target" -v "$root/out:/shots" -e NODE_PATH=/tmp/regression/node_modules -e "IL2GM8_SIGNED_PASSWORD=$password" -e "IL2GM8_EMPTY_TABLE=$1" \
    -v "$here/signed-browser.cjs:/signed-browser.cjs:ro" "$browser" -ec 'fc-cache /usr/local/share/fonts; node /signed-browser.cjs'
}
check_page false
query il2gm8_followup -e 'DELETE FROM project; SELECT COUNT(*) AS fixture_row_count FROM project;'
check_page true
