#!/usr/bin/env bash
# Trusted, disposable Linux lab only. Never select the default Docker context.
set -euo pipefail
[[ $# == 5 && $1 == unix:///* && $2 =~ ^[a-zA-Z0-9:-]+$ && $3 =~ ^sha256:[0-9a-f]{64}$ ]] || {
  echo "usage: $0 unix:///path/to/lab.sock ENGINE_ID IMAGE_ID PUBLIC_FIXTURE_DIR PRIVATE_FIXTURE_DIR" >&2
  exit 2
}
unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
export DOCKER_HOST="$1"
engine=$2 image=$3
[[ $(docker info --format '{{.ID}}') == "$engine" ]]
[[ $(docker info --format '{{.DefaultRuntime}}') == runc ]]
[[ $(docker info --format '{{json .Labels}}') == *'"medai.fixture=gpu-isolated"'* ]]
running=$(docker ps -q)
[[ -z "$running" ]]
[[ $(docker image inspect "$image" --format '{{len .Config.Volumes}}') == 0 ]]
for dir in "$4" "$5"; do
  [[ "$dir" == /* && "$dir" != *,* && -f "$dir/sample.txt" ]]
done
evidence=$(mktemp -d ./gpu-evidence.XXXXXXXX)
echo "Evidence: $evidence"
nvidia-smi --query-gpu=index,uuid,name,memory.used,utilization.gpu --format=csv,noheader,nounits | tee "$evidence/host.csv"
awk -F', *' '$3!="NVIDIA L20" || $4!="0" || $5!="0" || seen[$2]++ {exit 1} END {if(NR!=8)exit 1}' "$evidence/host.csv"
mapfile -t ids < <(awk -F', *' '{print $2}' "$evidence/host.csv")
base=(--rm --pull never --network none --cap-drop ALL --security-opt no-new-privileges
  --pids-limit 512 --memory 8g --cpus 4 --storage-opt size=2G
  --mount "type=bind,src=$4,dst=/public,readonly" --mount "type=bind,src=$5,dst=/private,readonly"
  --env HOME=/tmp --env PYTHONDONTWRITEBYTECODE=1 --entrypoint python)
cat >"$evidence/check.py" <<'PY'
import glob, os, subprocess, sys, torch
uid, expected = sys.argv[1:]
assert os.getuid() == os.getgid() == int(uid) != 0
assert os.listdir('/sys/class/net') == ['lo']
assert 0 < os.statvfs('/').f_blocks * os.statvfs('/').f_frsize <= 2 * 1024**3
for path in ('/private', '/public'):
    assert os.statvfs(path).f_flag & os.ST_RDONLY
    assert open(path+'/sample.txt','rb').read(1)
if expected == 'none':
    assert torch.cuda.device_count() == 0 and not glob.glob('/dev/nvidia[0-9]*')
    print('cpu-isolated')
    sys.exit()
devices = expected.split(',')
assert len(set(devices)) == len(devices) == torch.cuda.device_count()
visible = subprocess.check_output(['nvidia-smi','--query-gpu=uuid','--format=csv,noheader'],text=True).split()
assert sorted(visible) == sorted(devices), visible
import monai
# Equal mini-batches, one shared SGD update. No peer access required.
torch.manual_seed(37)
net = torch.nn.Linear(8, 2).cuda(0)
opt = torch.optim.SGD(net.parameters(),lr=0.05)
before = net.weight.detach().clone()
grads = []
for i in range(len(devices)):
    replica = torch.nn.Linear(8, 2).cuda(i)
    replica.load_state_dict(net.state_dict())
    x = torch.randn(32, 8, device=f'cuda:{i}')
    loss = replica(x).square().mean()
    loss.backward()
    local = [p.grad.detach().cpu() for p in replica.parameters()]
    assert all(torch.isfinite(g).all() and g.norm() > 0 for g in local)
    grads.append(local)
    print('cuda', i, 'loss', loss.item(), 'weight-grad', local[0].norm().item())
for param, parts in zip(net.parameters(), zip(*grads)):
    param.grad = torch.stack(parts).mean(0).to(param.device)
opt.step()
assert not torch.equal(before,net.weight)
torch.save(net.state_dict(),'/tmp/test.pt')
x = x.to(net.weight.device)
copy = torch.nn.Linear(8,2).cuda()
copy.load_state_dict(torch.load('/tmp/test.pt',weights_only=True))
torch.testing.assert_close(copy(x),net(x))
print(expected,uid,torch.__version__,monai.__version__,loss.item(),'checkpoint-ok')
PY
run() {
  local uid=$1 id=$2
  shift 2
  docker run -i "${base[@]}" --user "$uid:$uid" "$@" "$image" -E -B - "$uid" "$id" <"$evidence/check.py" | tee "$evidence/$id.log"
}
run 31001 none --env NVIDIA_VISIBLE_DEVICES=void
for ((i=0;i<8;i+=2)); do
  run 31001 "${ids[i]}" --gpus "driver=nvidia,device=${ids[i]}" &
  first=$!
  run 31002 "${ids[i+1]}" --gpus "driver=nvidia,device=${ids[i+1]}" &
  second=$!
  result=0
  wait "$first" || result=1
  wait "$second" || result=1
  ((result==0)) || exit 1
done
pair="${ids[0]},${ids[1]}"
# Docker parses --gpus as CSV. Quote the entire device field.
run 31001 "$pair" --gpus "driver=nvidia,\"device=$pair\""
[[ $(docker info --format '{{.ID}}') == "$engine" ]]
running=$(docker ps -q)
[[ -z "$running" ]]
printf '%s\n' "$engine" cpu-isolated "${ids[@]}" >"$evidence/verified"
echo "Review $evidence before publishing verified to the isolated node."
