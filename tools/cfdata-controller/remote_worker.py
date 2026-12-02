#!/usr/bin/env python3
"""Host-side SSH orchestration only. CFData runs exclusively in inner Debian."""
import base64, io, json, os, re, shlex, signal, sys, tarfile, time
from pathlib import Path
from remote import router, jump, INNER, HOSTS, StandbyJump
CANCEL=False
def worker_script(d,colo,concurrency=30,min_mbs=0,speed_limit=0):
    args=['/usr/local/bin/cfdata-web','-cli','-config',d+'/config.json','-github=false','-mode','nsb','-nsbfile',d+'/input.txt','-nsbiptype','ipv4','-nsbthreads','30','-nsbdelay','99999','-nsbfallbackport','443','-nsbtls=true','-nsbresultlimit','20001','-nsbspeedtest','1','-nsbspeedmin','0','-nsbspeedlimit','20001','-nsbqualified=false','-nsburl','https://speed.cloudflare.com/__down?bytes=99999999','-format','txt','-fields','ipport,dc','-nsbout',d+'/native.txt','-progress=true','-nocolor=true']
    args[args.index('-nsbthreads')+1]=str(concurrency or 30)
    args[args.index('-nsbspeedmin')+1]=str(min_mbs)
    # Native 0 disables downloads; > max input count implements unlimited.
    args[args.index('-nsbspeedlimit')+1]=str(speed_limit or 20001)
    if colo:args+=['-nsbdc',colo]
    return '''#!/bin/bash
set -u
cd %s || exit 99
# Same-ID duplicates must not write PID/exit evidence owned by the first worker.
exec 8>worker.lock
flock -n 8 || exit 91
exec 9>/data/cfdata/web-remote-workers/run.lock
flock -n 9 || { echo 91 > worker.exit; exit 91; }
echo $$ > worker.pid
trap 'echo $? > worker.exit' EXIT
if ps -eo args | grep -E '^/usr/local/bin/cfdata-web .*cli' >/dev/null; then echo 'Existing native CLI conflict' > native.log; exit 92; fi
for f in locations.json GeoLite2-ASN.mmdb; do [ ! -f /data/cfdata/$f ] || cp /data/cfdata/$f .; done
%s </dev/null >native.log 2>&1 &
p=$!; echo "$p" > native.pid
trap 'kill -TERM "$p" 2>/dev/null || true; wait "$p"; exit 143' TERM INT
wait "$p"
rc=$?
exit "$rc"
''' % (shlex.quote(d),shlex.join(args))
def cancel_query(d):
    """Signal only a verified worker for this exact job, never a reused PID."""
    return 'd='+shlex.quote(d)+'''
p=$(cat "$d/worker.pid") || exit 98
case "$p" in ""|*[!0-9]*) exit 98;; esac
[ "$p" -gt 1 ] || exit 98
argv=()
mapfile -d '' -t argv < "/proc/$p/cmdline" || exit 98
if [[ ${argv[0]##*/} == bash && ${argv[1]-} == "$d/run.sh" ]]; then
    kill -TERM "$p"
fi
'''
def status_query(d):
    """Inner-container bash query; no missing exit marker implies liveness."""
    return 'd='+shlex.quote(d)+'''
set -o pipefail
state=NOT_STARTED
# ENOENT is evidence only when every existing ancestor is searchable.
ancestor="$d"
while [ -n "$ancestor" ]; do
    if [ -d "$ancestor" ] && [ ! -x "$ancestor" ]; then exit 97; fi
    [ "$ancestor" != / ] || break
    ancestor=${ancestor%/*}
    [ -n "$ancestor" ] || ancestor=/
done
live=0; uncertain=0
[ -r /proc/self/cmdline ] || exit 98
for proc in /proc/[0-9]*; do
    [ -d "$proc" ] || continue
    if [ ! -r "$proc/cmdline" ]; then
        [ ! -d "$proc" ] || uncertain=1
        continue
    fi
    argv=()
    if ! mapfile -d '' -t argv < "$proc/cmdline" 2>/dev/null; then
        [ ! -d "$proc" ] || uncertain=1
        continue
    fi
    if [[ ${argv[0]##*/} == bash && ${argv[1]-} == "$d/run.sh" ]]; then
        live=1; break
    fi
    case "${argv[0]##*/}" in
        cfdata|cfdata-web)
            for ((i=1; i+1<${#argv[@]}; i++)); do
                if [[ ${argv[i]} == -config && ${argv[i+1]} == "$d/config.json" ]]; then
                    live=1; break
                fi
            done;;
    esac
    [ "$live" = 0 ] || break
done
if [ "$live" = 1 ]; then
    state=RUNNING
elif [ "$uncertain" = 1 ]; then
    state=UNKNOWN
elif [ -f "$d/worker.exit" ]; then
    code=$(cat "$d/worker.exit") || exit 97
    if [[ "$code" =~ ^[0-9]{1,3}$ ]] && ((10#$code <= 255)); then
        state=$code
    else
        state=UNKNOWN
    fi
elif [ -e "$d/worker.pid" ] || [ -e "$d/native.pid" ]; then
    state=ORPHANED
elif [ -d "$d" ]; then
    [ -r "$d" ] && [ -x "$d" ] || exit 97
elif [ -e "$d" ]; then
    exit 97
fi
printf 'STATE:%s\\nLOG:' "$state"
if [ -f "$d/native.log" ]; then tail -c 524288 "$d/native.log" | base64 -w0 || exit 97; fi
printf '\\nNATIVE:'
if [ -f "$d/native.txt" ]; then base64 -w0 "$d/native.txt" || exit 97; fi
printf '\\n'
'''
def parse_packet(s):
    vals={}
    for l in s.splitlines():
        k,sep,v=l.partition(':')
        if not sep or k in vals:raise ValueError('malformed status packet')
        vals[k]=v
    state=vals.get('STATE','')
    if state=='RUNNING':code=None
    elif state in ('NOT_STARTED','ORPHANED','UNKNOWN'):code=state
    elif re.fullmatch(r'[0-9]{1,3}',state) and int(state)<=255:code=int(state)
    else:raise ValueError('missing or invalid STATE')
    return code,base64.b64decode(vals.get('LOG',''),validate=True),base64.b64decode(vals.get('NATIVE',''),validate=True)
def remote_read(command,attempts=3,*,standby=None):
    last=None
    for i in range(attempts):
        last=(standby.router(command,timeout=60) if standby else router(command,host=HOSTS[i%2],timeout=60))
        if last[0]==0:return last
    return last
def launch_host(*,standby=None):
    diagnostics=b''
    hosts=(standby.host,)*3 if standby else (*HOSTS,HOSTS[0])
    for host in hosts:
        rc,out,err=(standby.jump('printf CFDATA_READY',timeout=25) if standby else jump('printf CFDATA_READY',host=host,timeout=25))
        diagnostics+=('preflight '+host+' exit '+str(rc)+'\n').encode()+err
        if rc==0 and out==b'CFDATA_READY':return host,diagnostics
    return None,diagnostics

def run(local,colo,concurrency=30,min_mbs=0,speed_limit=0,ssh_jump='domestic1'):
    global CANCEL
    local=Path(local);ident=local.name
    if not re.fullmatch(r'\d{8}T\d{6}\.\d{9}',ident):raise ValueError('invalid job ID')
    if ssh_jump not in ('domestic1', 'standby'):raise ValueError('invalid SSH jump ID')
    standby_options={}
    standby=None
    if ssh_jump=='standby':
        standby=StandbyJump.configured()
        if standby is None:
            (local/'transport.log').write_text('Standby SSH jump is not configured\n')
            return 255
        standby_options={'standby': standby}
    d='/data/cfdata/web-remote-workers/'+ident
    script=worker_script(d,colo,concurrency,min_mbs,speed_limit)
    (local/'remote-worker.sh').write_text(script)
    (local/'command.json').write_text(json.dumps({'execution_host':INNER[-1]+'/docker:debian','directory':d,'worker_script':script},ensure_ascii=False,indent=2))
    archive=io.BytesIO()
    with tarfile.open(fileobj=archive,mode='w:gz') as t:
        for n,b in [('input.txt',(local/'input.txt').read_bytes()),('config.json',(local/'config.json').read_bytes()),('run.sh',script.encode())]:
            x=tarfile.TarInfo(n);x.size=len(b);x.mode=0o600;t.addfile(x,io.BytesIO(b))
    prepare='set -e; docker exec debian sh -c '+shlex.quote('mkdir -p '+d+'; chown 1000:1000 /data/cfdata/web-remote-workers '+d)+'; docker exec -i -u debian debian tar xzf - -C '+shlex.quote(d)+'; docker exec -u debian -d debian bash '+shlex.quote(d+'/run.sh')
    # A failed transport may still have launched the job: never blindly relaunch it.
    host,diagnostics=launch_host(**standby_options)
    (local/'transport.log').write_bytes(diagnostics)
    if host is None:return 255
    command=shlex.join(INNER+[prepare])
    rc,out,err=(standby.router(prepare,timeout=90,data=archive.getvalue()) if standby else jump(command,host=host,timeout=90,data=archive.getvalue()))
    with (local/'transport.log').open('ab') as f:f.write(out+err)
    (local/'remote.json').write_text(json.dumps({'directory':d,'router':INNER[-1].split('@',1)[-1],'container':'debian','ssh_jump':ssh_jump,'launch_transport_exit':rc}))
    absent_count=0
    absent_state=None
    for count in range(86400):
        # Cancellation is an independent exact-identity action: artifact errors
        # must not prevent TERM. A later status read still proves actual exit.
        if CANCEL:
            cancel='docker exec -u debian debian bash -c '+shlex.quote(cancel_query(d))
            cr=remote_read(cancel,**standby_options)
            with (local/'transport.log').open('ab') as f:f.write(cr[1]+cr[2])
        # Send only this job's artifacts, bounded to last 512 KiB of native log.
        query='docker exec -u debian debian bash -c '+shlex.quote(status_query(d))
        rr=remote_read(query,**standby_options)
        if rr[0]!=0:
            absent_count=0
            with (local/'transport.log').open('ab') as f:f.write(rr[2])
            time.sleep(3);continue
        try:
            code,log,native=parse_packet(rr[1].decode())
        except (ValueError,UnicodeError) as exc:
            absent_count=0
            with (local/'transport.log').open('ab') as f:f.write(('Invalid status packet: '+str(exc)+'\n').encode())
            time.sleep(3);continue
        (local/'native.log').write_bytes(log)
        if native:(local/'native.txt').write_bytes(native)
        if code in ('NOT_STARTED','ORPHANED'):
            absent_count=absent_count+1 if absent_state==code else 1
            absent_state=code
            if absent_count >= (15 if code=='NOT_STARTED' and rc==0 and not CANCEL else 3):
                local_exit=96 if code=='NOT_STARTED' else 95
                if CANCEL and code=='NOT_STARTED':local_exit=143
                description='not started' if code=='NOT_STARTED' else 'orphaned (no matching live process)'
                message='Remote job '+description+' after launch transport exit '+str(rc)+'; no native exit observed.'
                if local_exit==143:message='Cancelled unstarted job; '+message
                meta=json.loads((local/'remote.json').read_text())
                meta.update(local_exit=local_exit,observed_state=code,error=message)
                (local/'remote.json').write_text(json.dumps(meta))
                for name in ('transport.log','native.log'):
                    with (local/name).open('ab') as f:f.write(('\n'+message+'\n').encode())
                return local_exit
        else:
            absent_count=0
        if isinstance(code,int):
            (local/'remote.exit').write_text(str(code));return code
        time.sleep(2)
    return 99
def main():
    global CANCEL
    def stop(*_):
        global CANCEL
        CANCEL=True
    signal.signal(signal.SIGTERM,stop);signal.signal(signal.SIGINT,stop)
    args=sys.argv[1:]
    ssh_jump='domestic1'
    if args[:1]==['--ssh-jump']:
        if len(args)<3 or args[1] not in ('domestic1', 'standby'):
            sys.exit('invalid SSH jump ID')
        ssh_jump=args[1]
        args=args[2:]
    if not 1<=len(args)<=5:
        sys.exit('expected local directory followed by Colo, concurrency, minimum MB/s, and speed limit')
    return run(args[0],args[1] if len(args)>1 else '',int(args[2]) if len(args)>2 else 30,float(args[3]) if len(args)>3 else 0,int(args[4]) if len(args)>4 else 0,ssh_jump)
if __name__=='__main__':sys.exit(main())
