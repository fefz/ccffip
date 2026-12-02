import json
import os
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import remote
import remote_worker


class StandbyTransportTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.local = self.root / '20261124T010203.123456789'
        self.local.mkdir()
        (self.local / 'input.txt').write_text('192.0.2.1 443\n')
        (self.local / 'config.json').write_text('{}')
        self.env = self.enterContext(patch.dict(os.environ, {
            'CFDATA_STANDBY_SSH_HOST': 'standby.example.invalid',
            'CREDENTIALS_DIRECTORY': str(self.root),
        }, clear=True))

    def configure(self):
        for name in ('cfdata-standby-password', 'cfdata-standby-known-hosts'):
            (self.root / name).write_text('fixture placeholder only\n')

    def test_standby_without_credentials_never_executes_ssh(self):
        with patch.object(remote.subprocess, 'run') as spawn:
            self.assertEqual(remote_worker.run(self.local, '', ssh_jump='standby'), 255)
        spawn.assert_not_called()
        self.assertIn('not configured', (self.local / 'transport.log').read_text())

    def test_standby_preflight_failure_never_tries_primary_or_launches(self):
        self.configure()
        with patch.object(remote.subprocess, 'run', return_value=SimpleNamespace(returncode=255, stdout=b'', stderr=b'fixture failure')) as spawn:
            self.assertEqual(remote_worker.run(self.local, '', ssh_jump='standby'), 255)
        self.assertEqual(spawn.call_count, 3)
        for call in spawn.call_args_list:
            self.assertEqual(call.args[0][-2:], ['root@standby.example.invalid', 'printf CFDATA_READY'])

    def test_standby_owns_preflight_single_launch_and_exact_run_cancel_and_reads(self):
        self.configure()
        replies = [(0, b'CFDATA_READY'), (124, b''), (0, b'')]+[(97, b'')]*3+[(0, b''), (0, b'STATE:143\n')]
        with patch.object(remote_worker, 'CANCEL', True), patch.object(remote_worker.time, 'sleep'), patch.object(remote.subprocess, 'run', side_effect=[SimpleNamespace(returncode=rc, stdout=out, stderr=b'') for rc, out in replies]) as spawn:
            self.assertEqual(remote_worker.run(self.local, '', ssh_jump='standby'), 143)
        self.assertEqual(spawn.call_count, len(replies))
        cmds = []
        for call in spawn.call_args_list:
            args = call.args[0]
            self.assertEqual(args[:5], ['sshpass', '-f', str(self.root / 'cfdata-standby-password'), 'ssh', '-F'])
            self.assertNotIn('SSHPASS', call.kwargs['env'])
            self.assertEqual(args[-2], 'root@standby.example.invalid')
            for required in ['StrictHostKeyChecking=yes','ControlPath=none','GlobalKnownHostsFile=/dev/null',f'UserKnownHostsFile={self.root}/cfdata-standby-known-hosts']:
                self.assertIn(required, args)
            cmds.append(args[-1])
        self.assertEqual(cmds[0], 'printf CFDATA_READY')
        self.assertTrue(all('ProxyCommand=/usr/bin/tailscale nc %h %p' in cmd for cmd in cmds[1:]))
        self.assertEqual(sum('tar xzf' in cmd for cmd in cmds), 1)
        self.assertTrue(all(self.local.name in cmd for cmd in cmds[1:]))
        self.assertIn('kill -TERM', cmds[2])
        self.assertTrue(all('STATE:%s' in cmd for cmd in cmds[3:6]))
        self.assertIn('kill -TERM', cmds[6])
        self.assertIn('STATE:%s', cmds[7])
        self.assertEqual((self.local / 'remote.exit').read_text(), '143')
        self.assertEqual(json.loads((self.local / 'remote.json').read_text())['ssh_jump'], 'standby')
