import os
import subprocess
import tempfile
import unittest
from pathlib import Path
import remote_worker as worker
from unittest.mock import patch
import json


class RunTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.local = Path(self.tmp.name) / '20261117T123456.123456789'
        self.local.mkdir()
        (self.local / 'input.txt').write_bytes(b'192.0.2.1:443\n')
        (self.local / 'config.json').write_bytes(b'{}')
        self.addCleanup(setattr, worker, 'CANCEL', False)
        worker.CANCEL = False

    def invoke(self, replies, launch=255):
        iterator=iter(replies)
        status_reads=[]
        def dispatch(command):
            if 'kill -TERM' in command:
                return (98, b'', b'no verified worker')
            status_reads.append(command)
            return next(iterator)
        with patch.object(worker, 'launch_host', return_value=('fixture', b'')), patch.object(worker, 'jump', return_value=(launch, b'', b'lost response')) as jump, patch.object(worker, 'remote_read', side_effect=dispatch) as read, patch.object(worker.time, 'sleep'):
            result = worker.run(self.local, '')
            self.assertEqual(jump.call_count, 1, 'launch must never be replayed')
            import io, tarfile, hashlib
            with tarfile.open(fileobj=io.BytesIO(jump.call_args.kwargs['data']), mode='r:gz') as archive:
                self.assertEqual(archive.getnames(), ['input.txt', 'config.json', 'run.sh'])
                for name in ('input.txt', 'config.json'):
                    self.assertEqual(hashlib.sha256(archive.extractfile(name).read()).digest(), hashlib.sha256((self.local / name).read_bytes()).digest())
            self.assertIn(self.local.name, jump.call_args.args[0])
        return result, len(status_reads)

    def test_lost_launch_response_but_live_job_never_relaunches(self):
        running = (0, b'STATE:RUNNING\nLOG:\nNATIVE:\n', b'')
        replies = [running] * 5 + [(0, b'STATE:0\n', b'')]
        self.assertEqual(self.invoke(replies), (0, len(replies)))

    def test_read_failures_and_malformed_packets_break_absence_confirmation(self):
        empty = (0, b'STATE:NOT_STARTED\n', b'')
        done = (0, b'STATE:0\nLOG:eA==\nNATIVE:eQo=\n', b'')
        replies = [empty, empty, (255, b'', b'timeout'), empty, empty, (97, b'', b'read failed'), empty, empty, (0, b'LOG:\n', b''), empty, empty, (0, b'STATE:UNKNOWN\n', b''), (0, b'STATE:RUNNING\n', b''), done]
        self.assertEqual(self.invoke(replies), (0, len(replies)))
        self.assertEqual((self.local / 'remote.exit').read_text(), '0')
        self.assertEqual((self.local / 'native.txt').read_bytes(), b'y\n')

    def test_cancel_is_sent_when_artifact_read_fails(self):
        worker.CANCEL = True
        status_replies = iter([(97, b'STATE:RUNNING\n', b'artifact unreadable'), (0, b'STATE:143\n', b'')])
        cancels = []
        def read(command):
            if 'kill -TERM' in command:
                cancels.append(command)
                return (0, b'', b'')
            return next(status_replies)
        with patch.object(worker, 'launch_host', return_value=('fixture', b'')), patch.object(worker, 'jump', return_value=(0, b'', b'')), patch.object(worker, 'remote_read', side_effect=read), patch.object(worker.time, 'sleep'):
            self.assertEqual(worker.run(self.local, ''), 143)
        self.assertGreaterEqual(len(cancels), 1, 'artifact failure must not suppress exact-identity cancellation')
        self.assertEqual((self.local / 'remote.exit').read_text(), '143')

    def test_cancel_confirmed_unstarted_returns_local_143_without_kill(self):
        worker.CANCEL = True
        replies = [(0, b'STATE:NOT_STARTED\n', b'')] * 3
        self.assertEqual(self.invoke(replies, launch=0), (143, 3))
        self.assertFalse((self.local / 'remote.exit').exists())
        meta = json.loads((self.local / 'remote.json').read_text())
        self.assertEqual(meta['local_exit'], 143)
        self.assertIn('cancel', meta['error'].lower())

    def test_confirmed_orphan_is_local_95_not_native_exit(self):
        orphan = (0, b'STATE:ORPHANED\n', b'')
        replies = [orphan, orphan, (255, b'', b'timeout'), orphan, orphan, (0, b'STATE:UNKNOWN\n', b''), orphan, orphan, orphan]
        self.assertEqual(self.invoke(replies), (95, len(replies)))
        self.assertFalse((self.local / 'remote.exit').exists())
        meta = json.loads((self.local / 'remote.json').read_text())
        self.assertEqual(meta['local_exit'], 95)
        self.assertEqual(meta['observed_state'], 'ORPHANED')

    def test_successful_launch_empty_job_is_bounded_at_fifteen_observations(self):
        empty = (0, b'STATE:NOT_STARTED\n', b'')
        self.assertEqual(self.invoke([empty] * 15, launch=0), (96, 15))

    def test_successful_launch_has_fifteen_observation_startup_grace(self):
        empty = (0, b'STATE:NOT_STARTED\n', b'')
        self.assertEqual(self.invoke([empty] * 14 + [(0, b'STATE:0\n', b'')], launch=0), (0, 15))

    def test_launch_failure_and_confirmed_empty_job_is_bounded_local_failure(self):
        reply = (0, b'STATE:NOT_STARTED\nLOG:\nNATIVE:\n', b'')
        result, reads = self.invoke([reply] * 4)
        self.assertEqual((result, reads), (96, 3))
        metadata = json.loads((self.local / 'remote.json').read_text())
        self.assertEqual(metadata['local_exit'], 96)
        self.assertEqual(metadata['observed_state'], 'NOT_STARTED')
        self.assertIn('not started', (self.local / 'native.log').read_text().lower())
        self.assertFalse((self.local / 'remote.exit').exists())
        self.assertFalse((self.local / 'worker.exit').exists())


class WorkerLockTests(unittest.TestCase):
    def test_duplicate_same_job_does_not_overwrite_active_evidence(self):
        import fcntl
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp)
            (d / 'worker.pid').write_text('12345')
            (d / 'worker.exit').write_text('active evidence')
            with (d / 'worker.lock').open('w') as job_lock, (d / 'global.lock').open('w') as global_lock:
                fcntl.flock(job_lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                fcntl.flock(global_lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                script = worker.worker_script(str(d), '').replace('/data/cfdata/web-remote-workers/run.lock', str(d / 'global.lock'))
                p = subprocess.run(['bash', '-c', script], capture_output=True, timeout=5)
            self.assertEqual(p.returncode, 91)
            self.assertEqual((d / 'worker.exit').read_text(), 'active evidence')
            self.assertEqual((d / 'worker.pid').read_text(), '12345')


class StatusTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.d = Path(self.tmp.name) / 'job with space'
        self.d.mkdir()

    def status(self):
        p = subprocess.run(['bash', '-c', worker.status_query(str(self.d))], capture_output=True, timeout=10)
        self.assertEqual(p.returncode, 0, p.stderr)
        return worker.parse_packet(p.stdout.decode())[0]

    def test_live_exact_worker_wins_over_premature_exit_and_pid_mismatch(self):
        script = self.d / 'run.sh'
        script.write_text('#!/bin/bash\nwhile :; do sleep 1; done\n')
        p = subprocess.Popen(['bash', str(script)], start_new_session=True)
        self.addCleanup(lambda: (os.killpg(p.pid, 15), p.wait()))
        (self.d / 'worker.pid').write_text(str(os.getpid()))
        (self.d / 'worker.exit').write_text('0\n')
        self.assertIsNone(self.status())

    def test_absent_process_uses_exit_or_reports_orphaned_pid(self):
        for pid in ('999999999', str(os.getpid())):
            (self.d / 'worker.pid').write_text(pid)
            self.assertEqual(self.status(), 'ORPHANED')
        (self.d / 'worker.exit').write_text('0\n')
        self.assertEqual(self.status(), 0)
        (self.d / 'worker.exit').write_text('broken')
        self.assertEqual(self.status(), 'UNKNOWN')

    def test_cancel_rejects_pid_for_other_process_even_with_job_path_argument(self):
        import sys
        p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(30)', str(self.d / 'run.sh')])
        self.addCleanup(lambda: (p.terminate(), p.wait()))
        (self.d / 'worker.pid').write_text(str(p.pid))
        result = subprocess.run(['bash', '-c', worker.cancel_query(str(self.d))], capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIsNone(p.poll())

    def test_inaccessible_parent_is_read_error_not_absence(self):
        import pwd
        if os.geteuid() != 0:
            self.skipTest('requires root to exercise an unprivileged permission failure')
        parent = self.d.parent
        parent.chmod(0o700)
        nobody = pwd.getpwnam('nobody').pw_uid
        result = subprocess.run(['bash', '-c', worker.status_query(str(self.d))], capture_output=True, timeout=10, user=nobody)
        self.assertNotEqual(result.returncode, 0, result.stdout)

    def test_log_read_error_is_not_successful_status_packet(self):
        (self.d / 'worker.exit').write_text('0')
        (self.d / 'native.log').write_text('native output')
        query = 'tail() { return 23; }; '+worker.status_query(str(self.d))
        result = subprocess.run(['bash', '-c', query], capture_output=True, timeout=10)
        self.assertNotEqual(result.returncode, 0, result.stdout)

    def test_native_exact_config_fallback_and_pid_mismatch(self):
        import sys
        def native(config):
            p = subprocess.Popen(['/usr/local/bin/cfdata-web', '-c', 'import time; time.sleep(30)', '-config', str(config)], executable=sys.executable)
            self.addCleanup(lambda: (p.terminate(), p.wait()))
            return p
        wrong = native(self.d / 'config.json.other')
        (self.d / 'native.pid').write_text(str(wrong.pid))
        self.assertEqual(self.status(), 'ORPHANED')
        native(self.d / 'config.json')
        (self.d / 'worker.exit').write_text('0')
        self.assertIsNone(self.status())

    def test_cancel_verified_live_worker(self):
        script = self.d / 'run.sh'
        script.write_text('while :; do sleep 1; done\n')
        p = subprocess.Popen(['bash', str(script)], start_new_session=True)
        def cleanup():
            try:os.killpg(p.pid, 15)
            except ProcessLookupError:pass
            p.wait()
        self.addCleanup(cleanup)
        (self.d / 'worker.pid').write_text(str(p.pid))
        result = subprocess.run(['bash', '-c', worker.cancel_query(str(self.d))], capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(p.wait(timeout=5), -15)

    def test_empty_and_missing_directories_are_not_started(self):
        self.assertEqual(self.status(), 'NOT_STARTED')
        self.d.rmdir()
        self.assertEqual(self.status(), 'NOT_STARTED')


class PacketTests(unittest.TestCase):
    def test_missing_or_invalid_state_is_rejected(self):
        for packet in ('', 'LOG:eA==\n', 'STATE:garbage\n', 'STATE:RUNNING\nLOG:!!!\n', 'STATE:RUNNING\nSTATE:0\n'):
            with self.subTest(packet=packet), self.assertRaises(ValueError):
                worker.parse_packet(packet)

    def test_explicit_states_preserve_legacy_tuple(self):
        for state, code in [('RUNNING', None), ('0', 0), ('NOT_STARTED', 'NOT_STARTED'), ('ORPHANED', 'ORPHANED'), ('UNKNOWN', 'UNKNOWN')]:
            with self.subTest(state=state):
                self.assertEqual(worker.parse_packet('STATE:'+state+'\nLOG:eA==\nNATIVE:eQo=\n'), (code, b'x', b'y\n'))
