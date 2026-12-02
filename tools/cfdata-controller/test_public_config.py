import json
import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch
from types import SimpleNamespace
import remote
import remote_worker

class PublicConfigTests(unittest.TestCase):
    def test_environment_configures_routes_without_deployment_inventory(self):
        env = {k:v for k,v in os.environ.items() if k not in ('SSHPASS','GH_TOKEN')}
        env.update(CFDATA_JUMP_HOSTS='primary.example.invalid,backup.example.invalid',
                   CFDATA_ROUTER_TARGET='root@router.example.invalid',
                   CFDATA_ROUTER_KNOWN_HOSTS='/example/router-pins')
        p = subprocess.run([sys.executable, '-c',
            'import json,remote; print(json.dumps([remote.HOSTS,remote.INNER]))'],
            env=env,capture_output=True,text=True,check=True)
        hosts, inner = json.loads(p.stdout)
        self.assertEqual(hosts, ['primary.example.invalid','backup.example.invalid'])
        self.assertEqual(inner[-1], 'root@router.example.invalid')
        self.assertIn('UserKnownHostsFile=/example/router-pins', inner)
        self.assertIn('StrictHostKeyChecking=yes', inner)

    def test_primary_jump_requires_pinned_key_and_runtime_secret(self):
        with patch.dict(os.environ, {'SSHPASS':'test-only-placeholder','CFDATA_JUMP_KNOWN_HOSTS':'/example/jump-pins'}), patch.object(remote.subprocess,'run',return_value=SimpleNamespace(returncode=0,stdout=b'',stderr=b'')) as call:
            remote.jump('printf fixture')
            args=call.call_args.args[0]
            self.assertIn('StrictHostKeyChecking=yes',args)
            self.assertIn('UserKnownHostsFile=/example/jump-pins',args)
            self.assertNotIn('test-only-placeholder',args)

    def test_invalid_configuration_fails_before_transport(self):
        for value in ('one.example.invalid', 'a.example.invalid,-bad', 'a.example.invalid,b.example.invalid,c.example.invalid'):
            env = {k:v for k,v in os.environ.items() if k not in ('SSHPASS','GH_TOKEN')}
            env['CFDATA_JUMP_HOSTS']=value
            p=subprocess.run([sys.executable,'-c','import remote'],env=env,capture_output=True)
            self.assertNotEqual(p.returncode,0)

    def test_disabled_scheduler_has_no_commands(self):
        script=Path('examples/measurement-scheduler.disabled.sh').read_text()
        self.assertEqual([x for x in script.splitlines() if x.strip() and not x.startswith('#')], ['exit 0'])

    def test_generated_native_script_is_valid_bash_without_execution(self):
        p=subprocess.run(['bash','-n'],input=remote_worker.worker_script('/example/job', 'NRT', 30, 0, 0),text=True,capture_output=True)
        self.assertEqual(p.returncode,0,p.stderr)

if __name__ == '__main__': unittest.main()
