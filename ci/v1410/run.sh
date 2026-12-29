#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
# Do not run on a workstation. This job uses a disposable GitHub-hosted runner.
[[ "${GITHUB_ACTIONS:-}" == true && "${RUNNER_OS:-}" == Linux && "${RUNNER_ARCH:-}" == X64 ]]
[[ "$(id -u)" == 0 ]]
[[ "$TP819_PROJECT" =~ ^tp819-ci-[0-9]+-[0-9]+$ ]]
[[ "$TP819_LAB_DIR" == "$RUNNER_TEMP/$TP819_PROJECT/stack" && "$TP819_EVIDENCE" == "$RUNNER_TEMP/$TP819_PROJECT/evidence" ]]
MODE="${TP819_ACCEPTANCE_MODE:-source}"
case "$MODE" in
  source) [[ -z "${TP819_CANDIDATE_REF:-}" && -z "${TP819_CANDIDATE_CONFIG:-}" && -z "${TP819_CANDIDATE_APP:-}" ]];;
  raw|fixture)
    [[ "$TP819_CANDIDATE_REF" =~ ^ghcr\.io/thingspanel/thingspanel-connector-pleos-cloud@sha256:[0-9a-f]{64}$ && "$TP819_CANDIDATE_CONFIG" =~ ^sha256:[0-9a-f]{64}$ && "$TP819_CANDIDATE_APP" =~ ^sha256:[0-9a-f]{64}$ ]];;
  *) exit 1;;
esac
REPO=$(pwd -P)
CI="$REPO/ci/v1410"
BASE=$(dirname "$TP819_LAB_DIR")
mkdir -m 700 -p "$TP819_LAB_DIR" "$TP819_EVIDENCE" "$BASE/private"
# Only fixed stage statements and validated identifiers reach the uploaded artifact.
E="$TP819_EVIDENCE/acceptance.txt"
: > "$E"
STAGE=initialization
note(){ printf '%s\n' "$*" | tee -a "$E"; }
step(){ STAGE="$1"; shift; note "START $STAGE"; "$@" > "$BASE/private/$STAGE.log" 2>&1; note "PASS $STAGE"; }
finish(){
  rc=$?; set +e
  if ((rc)); then note "FAIL $STAGE exit=$rc (private logs withheld; no later acceptance gates claimed)"; fi
  if [[ -f "$TP819_LAB_DIR/docker-compose.yml" && -f "$TP819_LAB_DIR/.env" ]]; then
    if [[ "$STAGE" == start-official-stack || "$STAGE" == verify-official-platform || "$STAGE" == verify-stock-after-fixture-network ]]; then
      (cd "$TP819_LAB_DIR" && python3 - <<'PYDIAG'
import subprocess,re
# Classify only fixed error categories. Do not echo log lines or payloads.
for service in ('frontend','broker-owner','notification-core','notification-smtp','notification-gateway','encore-api','backend','mosquitto','thingsvis-studio'):
 p=subprocess.run(['docker','compose','logs','--no-color','--tail','100',service],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True,timeout=12)
 for category,pattern in [('file-permission-denied',r'permission denied|operation not permitted'),('file-missing',r'no such file or directory'),('db-auth-failure',r'password authentication failed'),('connection-refused',r'connection refused'),('tls-error',r'x509:|tls:'),('notification-plugin-endpoint',r'notification plugin endpoint is unavailable'),('nginx-upstream-resolution',r'host not found in upstream')]:
  if re.search(pattern,p.stdout,re.I): print(f'DIAG {service} {category}')
PYDIAG
      ) 2>/dev/null >> "$E" || true
    fi
    (cd "$TP819_LAB_DIR" && docker compose ps --format '{{.Service}} {{.State}} {{.Health}}') 2>/dev/null >> "$E"
  fi
  # Only fixed, nonsecret, predetermined gates can enter evidence.
  if [[ -f "$BASE/private/actual-owner-install.log" ]]; then
    grep -E '^FAIL DB GATE (invalid-install-id|query-transport|query-relation|query-column|query-auth|query-exit|row-count|row-json|row-shape|row-identity|text-json-shape|text-json-parse|forbidden-value|key-set|public-config)$' "$BASE/private/actual-owner-install.log" >> "$E" || true
  fi
  if [[ -f "$BASE/private/fixture-bridge-endpoints.log" ]]; then
    grep -E '^(PASS NET (backend|broker-owner) (identity|connected)|PASS NET mosquitto shared-namespace|FAIL NET (fixture|backend|broker-owner|mosquitto) (project|network-inspect|network-policy|network-membership|compose-lookup|compose-id|container-inspect|container-identity|shared-namespace|connect|post-inspect|post-membership) (invalid|transport|not-found|already-attached|permission|route-address|connectivity|other))$' "$BASE/private/fixture-bridge-endpoints.log" >> "$E" || true
  fi
  for log in "$BASE/private/actual-owner-install.log" "$BASE/private/actual-owner-discovery-bind.log" "$BASE/private/actual-current-history-online-unbind.log"; do
    if [[ -f "$log" ]]; then grep -E '^PASS GATE (signed catalog secret field contract and opt-out installation refused|missing secret pending config and zero upstream|actual enabled install and secret keys only in API|actual rootless runtime with secret injection and no pre-access upstream|actual runtime only on internal bridge and exact local DNS endpoints|actual broker shared namespace preserved after stock scope refresh|scoped installation database row contains names not secret values|actual tenant voucher form excludes cloud credentials|wrong ref opt-out and foreign tenant no discovery or upstream|foreign forged binding rejected or no telemetry and zero upstream|legitimate owner identity cache from actual TLS fixture|copied reference cannot trigger upstream or expose cloud secrets|actual owner bound identity and foreign detail denied|six fresh actual current measurements|six actual history measurements|owner online actual status|foreign tenant no current data|independent fixture status count and zero mutations|owner unbound access revoked and no later upstream|actual backend Agent logs contain no fixture secrets|exact raw packaged image healthy and zero upstream without fixture trust|exact packaged app digest in actual runtime)$' "$log" >> "$E" || true; fi
  done
  for temp_ct in "${ORIGINAL_CT:-}" "${APP_CT:-}"; do
    if [[ "$temp_ct" =~ ^[0-9a-f]{64}$ ]]; then docker rm "$temp_ct" >/dev/null 2>&1 || true; fi
  done
  # Stop any Agent-prepared container matching the test-only image and this unique network before removing fixture DNS.
  python3 - <<'PYCLEAN' >/dev/null 2>&1
import json,os,re,subprocess
p=os.environ['TP819_PROJECT']; net=p+'_p038_fixture'
try:
 expected=subprocess.check_output(['docker','image','inspect',p+'-p038:local','--format','{{.Id}}'],text=True).strip()
 n=json.loads(subprocess.check_output(['docker','network','inspect',net]))[0]
 assert n['Name']==net and n['Internal'] is True and n['IPAM']['Config'][0]['Subnet']=='192.0.2.0/24'
 for cid,meta in n.get('Containers',{}).items():
  if not re.fullmatch('[0-9a-f]{64}',cid):continue
  x=json.loads(subprocess.check_output(['docker','inspect',cid]))[0]
  if x['Image']==expected and re.fullmatch('tp-agent-prepared-[0-9a-f]{40}',x['Name'].lstrip('/')):
   subprocess.run(['docker','rm','-f',cid],check=True,stdout=subprocess.DEVNULL)
except Exception:pass
PYCLEAN
  # Runner is ephemeral; stopping only this uniquely named disposable stack.
  docker rm -f "$TP819_PROJECT-simulator" > /dev/null 2>&1 || true
  docker rm -f "tp-agent-$TP819_PROJECT" > /dev/null 2>&1 || true
  if [[ -f "$TP819_LAB_DIR/docker-compose.yml" && -f "$TP819_LAB_DIR/.env" ]]; then
    (cd "$TP819_LAB_DIR" && docker compose down --volumes --remove-orphans) > /dev/null 2>&1 || true
  fi
  # Remove only the exact isolated internal bridge after all network endpoints stopped.
  if [[ -f "$BASE/private/fixture-network-created" ]]; then
    if running=$(docker ps -q --filter "network=${TP819_PROJECT}_p038_fixture" 2>/dev/null) && [[ -z "$running" ]]; then
      if docker network rm "${TP819_PROJECT}_p038_fixture" >/dev/null 2>&1; then
        if [[ -f "$BASE/private/egress-deny-installed" ]]; then
          iptables -D DOCKER-USER -s 192.0.2.0/24 ! -d 192.0.2.0/24 -m comment --comment "$TP819_PROJECT-p038-only" -j REJECT >/dev/null 2>&1 || true
        fi
      fi
    fi
  fi
  rm -rf -- "$BASE/private" "$TP819_LAB_DIR"
  exit "$rc"
}
trap finish EXIT
note "P038 real platform acceptance: Linux x86_64 GitHub-hosted Docker Engine, no registry/market publication, synthetic fixtures only"
note "source $(git rev-parse HEAD)"
note "acceptance mode $MODE"
note "installer v1.4.10 commit a2c8b50b8caea78b704056494ee2a0445151c03b (frontend 1.4.10; backend/encore/broker 1.4.9)"
# codeload gzip bytes can differ across regions; verify the actual immutable Git
# object and release tag, then archive just the verified tree.
STAGE=release-source
git init -q "$BASE/private/installer-source"
git -C "$BASE/private/installer-source" remote add origin https://github.com/ThingsPanel/thingspanel-installer.git
step fetch-official-release git -C "$BASE/private/installer-source" fetch --depth=1 origin refs/tags/v1.4.10
STAGE=release-commit
actual=$(git -C "$BASE/private/installer-source" rev-parse 'FETCH_HEAD^{commit}')
[[ "$actual" == 'a2c8b50b8caea78b704056494ee2a0445151c03b' ]]
git -C "$BASE/private/installer-source" archive --format=tar "$actual" | tar -xf - -C "$TP819_LAB_DIR"
note "PASS pinned release tag/commit $actual"
cd "$TP819_LAB_DIR"
step prepare-isolated-stack python3 "$CI/prepare_stack.py" "$PWD"
step native-prepare python3 config/native/prepare.py
# Rendered Compose includes credentials, never write it into evidence.
STAGE=compose-isolation
python3 - <<'PY' > "$BASE/private/compose-isolation.log" 2>&1
import json,subprocess
x=json.loads(subprocess.check_output(['docker','compose','config','--format','json']))
assert not x['services']['postgres'].get('ports') and not x['services']['redis'].get('ports')
for service in x['services'].values():
 for p in service.get('ports',[]): assert p.get('host_ip')=='127.0.0.1'
assert x['networks']['thingspanel_network']['ipam']['config'][0]['subnet']=='172.31.219.0/24'
PY
note 'PASS Compose isolation (loopback only; private DB/Redis/network)'
STAGE=native-private-file-ownership
python3 - <<'PYOWN' > "$BASE/private/native-private-file-ownership.log" 2>&1
import pathlib, stat
root=pathlib.Path('config/native')
b=root/'broker'
s=b.stat()
assert s.st_uid==0 and s.st_gid==1883 and stat.S_IMODE(s.st_mode)==0o750
for name in ('owner.pem','plugin-token','services.json','owner-tokens.json'):
 s=(b/name).stat()
 assert (s.st_uid,s.st_gid,stat.S_IMODE(s.st_mode))==(1883,1883,0o440), name
for p in [*root.glob('notification-*.pem'),root/'internal.key']:
 s=p.stat()
 assert s.st_uid==0 and stat.S_IMODE(s.st_mode)==0o600,p.name
PYOWN
note 'PASS native Linux private file ownership (broker 1883:1883; root-only notification identities)'
step pull-official-images docker compose pull
step native-bootstrap python3 config/native/prepare.py --bootstrap
step start-official-stack docker compose up -d --pull never --wait --wait-timeout 360
step verify-official-platform python3 config/native/prepare.py --verify
STAGE=platform-version
python3 - <<'PY' > "$BASE/private/platform-version.log" 2>&1
import json,urllib.request
p='http://127.0.0.1:58140'
op=urllib.request.build_opener(urllib.request.ProxyHandler({}))
with op.open(p+'/api/v1/sys_version',timeout=15) as r: v=json.load(r)
assert v.get('data',v).get('version')=='v1.4.9'
with op.open(p+'/automation-core/v1/health',timeout=15) as r: h=json.load(r)
assert h['status']=='ok' and h['database']=='ok'
PY
note 'PASS actual platform Web/native APIs, scheduler, notification authentication, backend API v1.4.9'
# Validate the exact official AMD64 Agent binary against the signed release catalog, not a patched candidate.
mkdir -m 700 "$BASE/private/trust" "$BASE/private/catalog"
STAGE=official-agent-verification
python3 - <<'PY' > "$BASE/private/trust-material.log" 2>&1
import pathlib,sys
sys.path.insert(0,str(pathlib.Path('config/native').resolve()))
import update
p=pathlib.Path('../private/trust/official.pem').resolve(); p.write_bytes(update.PLUGIN_TRUST_PEM)
PY
OFFICIAL_CATALOG="$PWD/plugins/connectors/catalog-linux-amd64.json"
step official-signed-catalog python3 tools/plugin_catalog.py verify --trust-root "$BASE/private/trust/official.pem" --catalog "$OFFICIAL_CATALOG"
STAGE=official-catalog-pin
python3 - "$OFFICIAL_CATALOG" <<'PY' > "$BASE/private/catalog-pin.log" 2>&1
import json,sys
c=json.load(open(sys.argv[1])); assert c['release_tag']=='plugin-connectors-v1.0.2' and c['target_platform']=='linux/amd64'
assert c['agent_sha256']=='baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656'
PY
step official-agent-download curl --proto '=https' --tlsv1.2 -fLsS --retry 3 --max-time 180 'https://github.com/ThingsPanel/thingspanel-installer/releases/download/plugin-connectors-v1.0.2/tp-agent-linux-amd64' -o "$BASE/private/tp-agent-linux-amd64"
STAGE=official-agent-checksum
printf '%s  %s\n' 'baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656' "$BASE/private/tp-agent-linux-amd64" | sha256sum -c --status
chmod 700 "$BASE/private/tp-agent-linux-amd64"
note 'PASS official unmodified linux/amd64 Agent SHA256 baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656 (release plugin-connectors-v1.0.2; architecture-specific binary, no embedded VCS revision)'
# Build a test-only image from exact candidate tracked sources, with a fixture-only public trust anchor.
# No insecure TLS flag, runtime override of hostname, source patch, real Pleos call, or public image.
STAGE=fixture-material
mkdir -m 700 "$BASE/private/fixture" "$BASE/private/image-context"
if [[ "$MODE" == source ]]; then
  git -C "$REPO" archive --format=tar HEAD | tar -xf - -C "$BASE/private/image-context"
else
  STAGE=immutable-original-image
  python3 - <<'PYRAW' > "$BASE/private/immutable-original-image.log" 2>&1
import json,os,subprocess
r=os.environ['TP819_CANDIDATE_REF'];x=json.loads(subprocess.check_output(['docker','image','inspect',r]))[0]
assert x['Id']==os.environ['TP819_CANDIDATE_CONFIG'] and x['Os']=='linux' and x['Architecture']=='amd64' and r in x['RepoDigests']
c=x['Config'];assert c['User']=='65534:65534' and c['Entrypoint']==['/app'] and not c.get('Volumes') and not c.get('OnBuild')
assert not any(k.startswith(('PLEOS_OWNER_','SSL_CERT_FILE=','SSL_CERT_DIR=')) for k in c.get('Env',[]))
PYRAW
  # Only create/no execute for exact app bytes. Registry child already pulled outside sudo.
  ORIGINAL_CT=$(docker create --platform linux/amd64 "$TP819_CANDIDATE_REF")
  [[ "$ORIGINAL_CT" =~ ^[0-9a-f]{64}$ ]]
  docker cp "$ORIGINAL_CT:/app" "$BASE/private/original-app" > "$BASE/private/original-app.log" 2>&1
  docker rm "$ORIGINAL_CT" >/dev/null
  ORIGINAL_CT=""
  [[ "sha256:$(sha256sum "$BASE/private/original-app" | cut -d' ' -f1)" == "$TP819_CANDIDATE_APP" ]]
  note "PASS exact original registry child $TP819_CANDIDATE_REF config $TP819_CANDIDATE_CONFIG app $TP819_CANDIDATE_APP"
  docker tag "$TP819_CANDIDATE_REF" "$TP819_PROJECT-p038:original"
  if [[ "$MODE" == fixture ]]; then
    printf 'FROM %s\n' "$TP819_PROJECT-p038:original" > "$BASE/private/image-context/Dockerfile"
  fi
fi
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$BASE/private/fixture/ca.key" > "$BASE/private/fixture-material.log" 2>&1
openssl req -x509 -new -key "$BASE/private/fixture/ca.key" -days 2 -subj '/CN=TP819 isolated synthetic CA only' -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' -out "$BASE/private/fixture/ca.pem" >> "$BASE/private/fixture-material.log" 2>&1
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$BASE/private/fixture/server.key" >> "$BASE/private/fixture-material.log" 2>&1
openssl req -new -key "$BASE/private/fixture/server.key" -subj '/CN=api.pleos.ai' -out "$BASE/private/fixture/server.csr" >> "$BASE/private/fixture-material.log" 2>&1
printf 'subjectAltName=DNS:api.pleos.ai\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\n' > "$BASE/private/fixture/server.ext"
openssl x509 -req -in "$BASE/private/fixture/server.csr" -CA "$BASE/private/fixture/ca.pem" -CAkey "$BASE/private/fixture/ca.key" -CAcreateserial -days 1 -extfile "$BASE/private/fixture/server.ext" -out "$BASE/private/fixture/server.pem" >> "$BASE/private/fixture-material.log" 2>&1
openssl verify -CAfile "$BASE/private/fixture/ca.pem" -verify_hostname api.pleos.ai "$BASE/private/fixture/server.pem" >> "$BASE/private/fixture-material.log" 2>&1
chmod 444 "$BASE/private/fixture/server.key" "$BASE/private/fixture/server.pem" "$BASE/private/fixture/ca.pem"
if [[ "$MODE" == raw ]]; then
  step tag-raw-original docker tag "$TP819_CANDIDATE_REF" "$TP819_PROJECT-p038:local"
else
  cp "$BASE/private/fixture/ca.pem" "$BASE/private/image-context/fixture-ca.pem"
  cat >> "$BASE/private/image-context/Dockerfile" <<'DOCKER'
# Synthetic isolated CI trust only; all production system roots excluded from this test image.
USER 0
RUN mkdir -m 0555 /fixture-empty-roots
COPY fixture-ca.pem /fixture-ca.pem
RUN chmod 0444 /fixture-ca.pem
ENV SSL_CERT_FILE=/fixture-ca.pem SSL_CERT_DIR=/fixture-empty-roots
USER 65534:65534
DOCKER
  note 'PASS fixture-only CA and normal TLS hostname verification; no production CA or endpoint changes'
  if [[ "$MODE" == fixture ]]; then
    [[ "$(find "$BASE/private/image-context" -maxdepth 1 -type f | wc -l | tr -d ' ')" == 2 ]]
    step build-ca-only-derivative docker build --pull=false --network=none --platform linux/amd64 -t "$TP819_PROJECT-p038:local" "$BASE/private/image-context"
  else
    step build-local-image docker build --platform linux/amd64 -t "$TP819_PROJECT-p038:local" "$BASE/private/image-context"
  fi
fi
IMAGE=$(docker image inspect "$TP819_PROJECT-p038:local" --format '{{.Id}}')
[[ "$IMAGE" =~ ^sha256:[0-9a-f]{64}$ ]]
STAGE=image-policy
python3 - "$IMAGE" <<'PY' > "$BASE/private/image-policy.log" 2>&1
import json,subprocess,sys,os
x=json.loads(subprocess.check_output(['docker','image','inspect',sys.argv[1]]))[0];assert x['Os']=='linux' and x['Architecture']=='amd64'
c=x['Config'];assert c['User']=='65534:65534' and not c.get('Volumes') and not c.get('OnBuild')
e=dict(s.split('=',1) for s in c.get('Env',[]) if '=' in s)
mode=os.environ.get('TP819_ACCEPTANCE_MODE','source')
if mode=='raw':
 assert 'SSL_CERT_FILE' not in e and 'SSL_CERT_DIR' not in e and x['Id']==os.environ['TP819_CANDIDATE_CONFIG']
else:
 assert e['SSL_CERT_FILE']=='/fixture-ca.pem' and e['SSL_CERT_DIR']=='/fixture-empty-roots'
if mode=='fixture':
 original=json.loads(subprocess.check_output(['docker','image','inspect',os.environ['TP819_CANDIDATE_REF']]))[0]
 base=original['RootFS']['Layers'];layers=x['RootFS']['Layers']
 assert layers[:len(base)]==base and len(layers)==len(base)+3
 assert c['Entrypoint']==original['Config']['Entrypoint']==['/app']
 oldenv=dict(s.split('=',1) for s in original['Config']['Env'])
 assert {k:v for k,v in e.items() if k not in ('SSL_CERT_FILE','SSL_CERT_DIR')}==oldenv
assert not any(k.startswith('PLEOS_OWNER_') for k in e)
PY
if [[ "$MODE" != source ]]; then
  STAGE=packaged-app-identity
  APP_CT=$(docker create --platform linux/amd64 "$TP819_PROJECT-p038:local")
  [[ "$APP_CT" =~ ^[0-9a-f]{64}$ ]]
  docker cp "$APP_CT:/app" "$BASE/private/installed-app" > "$BASE/private/installed-app.log" 2>&1
  docker rm "$APP_CT" >/dev/null
  APP_CT=""
  [[ "sha256:$(sha256sum "$BASE/private/installed-app" | cut -d' ' -f1)" == "$TP819_CANDIDATE_APP" ]]
  cmp "$BASE/private/original-app" "$BASE/private/installed-app"
  note "PASS $MODE exact /app bytes match immutable original $TP819_CANDIDATE_APP"
fi
note "PASS $MODE local image $IMAGE Linux AMD64 rootless and no owner secrets baked"
step build-simulator bash -c 'cd "$1" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$2" ./cmd/mock-pleos' _ "$REPO" "$BASE/private/fixture/simulator"
chmod 755 "$BASE/private/fixture/simulator"
step generate-fixture-credentials python3 - "$BASE/private/fixture/config.json" <<'PY'
import json,sys,secrets,pathlib
p=pathlib.Path(sys.argv[1]);p.write_text(json.dumps({'Brand':'kia','ClientID':'synthetic-'+secrets.token_hex(10),'ClientSecret':'synthetic-'+secrets.token_hex(24),'VIN':'TST'+secrets.token_hex(7).upper()}));p.chmod(0o444)
PY
# Preserve the exact stock private subnet and original notification SSRF policy.
# TEST-NET is rejected by the stock notification runtime; do not move notification/front
# services to it. A separate internal bridge is used only by the synthetic candidate
# and fixture, with two actual stock integration endpoints dual-attached after readiness.
FIXTURE_NET="${TP819_PROJECT}_p038_fixture"
STAGE=fixture-network-create
if docker network inspect "$FIXTURE_NET" >/dev/null 2>&1; then exit 1; fi
docker network create --driver bridge --internal --subnet 192.0.2.0/24 --ipv6=false "$FIXTURE_NET" > "$BASE/private/fixture-network-create.log" 2>&1
touch "$BASE/private/fixture-network-created"
iptables -I DOCKER-USER -s 192.0.2.0/24 ! -d 192.0.2.0/24 -m comment --comment "$TP819_PROJECT-p038-only" -j REJECT
touch "$BASE/private/egress-deny-installed"
iptables -C DOCKER-USER -s 192.0.2.0/24 ! -d 192.0.2.0/24 -m comment --comment "$TP819_PROJECT-p038-only" -j REJECT
step fixture-bridge-endpoints python3 "$CI/connect_fixture.py"
# The synthetic server has no published host ports. Only it owns private DNS alias api.pleos.ai.
step start-simulator docker run -d --name "$TP819_PROJECT-simulator" --network "$FIXTURE_NET" --network-alias api.pleos.ai --ip 192.0.2.240 --user 65534:65534 --read-only --cap-drop ALL --security-opt no-new-privileges --sysctl net.ipv4.ip_unprivileged_port_start=0 --mount "type=bind,source=$BASE/private/fixture/simulator,target=/app,readonly" --mount "type=bind,source=$BASE/private/fixture/config.json,target=/fixture/config.json,readonly" --mount "type=bind,source=$BASE/private/fixture/server.pem,target=/fixture/server.pem,readonly" --mount "type=bind,source=$BASE/private/fixture/server.key,target=/fixture/server.key,readonly" --entrypoint /app alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
STAGE=fixture-no-egress
# Inspect both bridges and exact endpoint set; the notification/frontend remain stock.
PYTHONPATH="$CI" python3 - <<'PY' > "$BASE/private/fixture-no-egress.log" 2>&1
import os,subprocess,json
from connect_fixture import namespace_matches
p=os.environ['TP819_PROJECT']; main=p+'_thingspanel_network'; fixture=p+'_p038_fixture'
def inspect_net(name):return json.loads(subprocess.check_output(['docker','network','inspect',name]))[0]
def inspect_container(name):return json.loads(subprocess.check_output(['docker','inspect',name]))[0]
n=inspect_net(main);f=inspect_net(fixture)
assert n['IPAM']['Config'][0]['Subnet']=='172.31.219.0/24'
assert f['Internal'] is True and f['EnableIPv6'] is False and f['IPAM']['Config'][0]['Subnet']=='192.0.2.0/24'
ids={}
for name,alias in (('backend','backend'),('broker-owner','mosquitto')):
 cid=subprocess.check_output(['docker','compose','ps','-q',name],text=True).strip()
 x=inspect_container(cid); cid=x['Id']; nets=x['NetworkSettings']['Networks']
 assert set(nets)=={main,fixture} and alias in nets[fixture]['Aliases']
 assert cid in n['Containers'] and cid in f['Containers']
 if name=='broker-owner':
  child=inspect_container(subprocess.check_output(['docker','compose','ps','-q','mosquitto'],text=True).strip())
  assert namespace_matches(p,x,child)
 ids[cid]=name
x=inspect_container(p+'-simulator');nets=x['NetworkSettings']['Networks']
assert set(nets)=={fixture} and nets[fixture]['IPAddress']=='192.0.2.240'
assert 'api.pleos.ai' in nets[fixture]['Aliases']
assert not x['HostConfig'].get('PortBindings')
assert set(f['Containers'])==set(ids)|{x['Id']}
for service in ('frontend','notification-core','notification-smtp','notification-unipush','notification-webhook'):
 cid=subprocess.check_output(['docker','compose','ps','-q',service],text=True).strip()
 x=inspect_container(cid);assert x['State']['Running'] and set(x['NetworkSettings']['Networks'])=={main}
PY
iptables -C DOCKER-USER -s 192.0.2.0/24 ! -d 192.0.2.0/24 -m comment --comment "$TP819_PROJECT-p038-only" -j REJECT
note 'PASS stock private network preserved; only backend/broker-owner (shared mosquitto namespace) dual-attached to internal fixture bridge; fixture TLS DNS and IPv4 outbound reject'
# Re-run the unmodified readiness gate after dual attachment, before any candidate starts.
step verify-stock-after-fixture-network python3 config/native/prepare.py --verify
# Sign only the isolated test catalog with a test root; never formal release.
step lab-signing-key openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$BASE/private/trust/lab-only-key.pem"
step lab-public-root openssl pkey -in "$BASE/private/trust/lab-only-key.pem" -pubout -out "$BASE/private/trust/lab-only-root.pem"
python3 - "$REPO/plugin-catalog-entry.example.json" "$BASE/private/catalog-entry.json" "$IMAGE" <<'PY'
import json,sys
p=json.load(open(sys.argv[1]));p.pop('delivery',None);p['image_id']=sys.argv[3];json.dump(p,open(sys.argv[2],'w'))
PY
step lab-sign-catalog python3 tools/plugin_catalog.py publish --key "$BASE/private/trust/lab-only-key.pem" --out "$BASE/private/catalog" --version "$TP819_PROJECT" --plugin-file "$BASE/private/catalog-entry.json"
step lab-verify-catalog python3 tools/plugin_catalog.py verify --trust-root "$BASE/private/trust/lab-only-root.pem" --catalog "$BASE/private/catalog/plugin-catalog.json"
step start-official-agent python3 tools/agent_host.py up --stack-dir "$PWD" --agent-dir "$PWD/.tp-agent" --agent-bin "$BASE/private/tp-agent-linux-amd64" --catalog "$BASE/private/catalog/plugin-catalog.json" --trust-root "$BASE/private/trust/lab-only-root.pem" --agent-image 'registry.cn-hangzhou.aliyuncs.com/thingspanel/thingspanel-go@sha256:eb1409e8804845420f634a74c314ffc6debd580e52c19d4e6ce8cb8d8e7b0281' --network "$FIXTURE_NET" --defer-scope-watcher
step actual-owner-install python3 "$CI/test_owner_stock.py" install
if [[ "$MODE" == raw ]]; then
  note 'PASS raw original image stock install/health only; no fixture trust, no owner access, no actual provider requests'
  exit 0
fi
step actual-owner-discovery-bind python3 "$CI/test_owner_stock.py" bind
step refresh-broker-scope python3 tools/scope_sync.py once --stack-dir "$PWD"
step actual-current-history-online-unbind python3 "$CI/test_owner_stock.py" readback
note 'PASS all fixed stock synthetic gates; no real Pleos API, hardware, commercial permission or public release'
