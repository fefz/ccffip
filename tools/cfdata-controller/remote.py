#!/usr/bin/env python3
"""Independent verification helper. Supply SSHPASS only at runtime.
Usage: python3 remote.py --router 'docker exec debian ...'
No credentials are written; mutations are never automatically retried.
"""
import argparse, os, re, shlex, stat, subprocess, sys
from dataclasses import dataclass
from pathlib import Path
# Public package: deployment addresses are runtime configuration, not inventory.
HOSTS = tuple(os.environ.get('CFDATA_JUMP_HOSTS', 'jump.example.invalid,jump-backup.example.invalid').split(','))
if len(HOSTS) != 2 or any(not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9.-]{0,252}', host) for host in HOSTS):
    raise ValueError('CFDATA_JUMP_HOSTS requires exactly two comma-separated hostnames or IPv4 addresses')
ROUTER_TARGET = os.environ.get('CFDATA_ROUTER_TARGET', 'root@router.example.invalid')
if not re.fullmatch(r'[A-Za-z0-9_-]+@[A-Za-z0-9][A-Za-z0-9.-]{0,252}', ROUTER_TARGET):
    raise ValueError('CFDATA_ROUTER_TARGET requires user@hostname or user@IPv4')
INNER = ['ssh','-o','UserKnownHostsFile='+os.environ.get('CFDATA_ROUTER_KNOWN_HOSTS', '/etc/cfdata-controller/router_known_hosts'),'-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=12','-o','ProxyCommand='+os.environ.get('CFDATA_TAILSCALE_BIN', '/usr/local/bin/tailscale')+' nc %h %p',ROUTER_TARGET]
@dataclass(frozen=True)
class StandbyJump:
    host: str
    password_file: Path
    known_hosts: Path

    @classmethod
    def configured(cls):
        host = os.environ.get('CFDATA_STANDBY_SSH_HOST', '')
        directory = Path(os.environ.get('CREDENTIALS_DIRECTORY', ''))
        label = r'[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?'
        if not directory.is_absolute() or len(host) > 253 or not re.fullmatch(label + r'(?:\.' + label + r')*', host):
            return None
        password = directory / 'cfdata-standby-password'
        pins = directory / 'cfdata-standby-known-hosts'
        try:
            for path in (password, pins):
                info = path.stat()
                if not stat.S_ISREG(info.st_mode) or not info.st_size:
                    return None
                with path.open('rb'):
                    pass
        except OSError:
            return None
        return cls(host, password, pins)

    def jump(self, command, timeout=90, data=None):
        # Do not reuse primary credentials, OpenSSH config, trust stores, or sockets.
        env = {k: v for k, v in os.environ.items() if k not in ('SSHPASS', 'GH_TOKEN')}
        args = ['sshpass', '-f', str(self.password_file), 'ssh', '-F', '/dev/null',
                '-o', 'StrictHostKeyChecking=yes', '-o', 'GlobalKnownHostsFile=/dev/null',
                '-o', 'UserKnownHostsFile='+str(self.known_hosts), '-o', 'VerifyHostKeyDNS=no',
                '-o', 'UpdateHostKeys=no', '-o', 'ControlPath=none', '-o', 'ClearAllForwardings=yes',
                '-o', 'PreferredAuthentications=password', '-o', 'PubkeyAuthentication=no',
                '-o', 'NumberOfPasswordPrompts=1', '-o', 'ConnectTimeout=12',
                '-o', 'ServerAliveInterval=10', '-o', 'ServerAliveCountMax=2', 'root@'+self.host, command]
        return _execute(args, timeout, data, env=env)

    def router(self, command, timeout=90, data=None):
        # The standby uses Debian's packaged Tailscale, not the primary's local install.
        inner = [option.replace('/usr/local/bin/tailscale', '/usr/bin/tailscale') for option in INNER]
        return self.jump(shlex.join(inner+[command]), timeout=timeout, data=data)

def jump(command, host=HOSTS[0], timeout=90, data=None):
    if not os.environ.get('SSHPASS'): raise RuntimeError('Set SSHPASS in runtime environment')
    args=['sshpass','-e','ssh','-o','StrictHostKeyChecking=yes','-o','UserKnownHostsFile='+os.environ.get('CFDATA_JUMP_KNOWN_HOSTS', '/etc/cfdata-controller/jump_known_hosts'),'-o','ControlMaster=auto','-o','ControlPersist=120','-o','ControlPath=/run/cfdata-controller-ssh-%C','-o','PreferredAuthentications=password','-o','PubkeyAuthentication=no','-o','KexAlgorithms=curve25519-sha256','-o','ConnectTimeout=12','-o','ServerAliveInterval=10','-o','ServerAliveCountMax=2','root@'+host,command]
    return _execute(args, timeout, data)

def _execute(args, timeout, data, **kwargs):
    try:
        p=subprocess.run(args,input=data,capture_output=True,timeout=timeout,**kwargs)
        return p.returncode,p.stdout,p.stderr
    except subprocess.TimeoutExpired as e:
        return 124,e.stdout or b'',e.stderr or b'transport timeout; re-read state before retrying mutations'
def router(command, host=HOSTS[0], timeout=90):
    return jump(shlex.join(INNER+[command]),host,timeout)
def main():
    p=argparse.ArgumentParser();p.add_argument('--router');p.add_argument('--jump');p.add_argument('--host',default=HOSTS[0]);p.add_argument('--timeout',type=int,default=90);a=p.parse_args()
    code,out,err=router(a.router,a.host,a.timeout) if a.router else jump(a.jump,a.host,a.timeout)
    sys.stdout.buffer.write(out);sys.stderr.buffer.write(err);return code
if __name__=='__main__':sys.exit(main())
