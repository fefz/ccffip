import unittest
import remote_worker
import remote
from unittest.mock import patch
from types import SimpleNamespace
class TransportContract(unittest.TestCase):
 def test_bounded_multiplexing(self):
  with patch.dict(remote.os.environ,{'SSHPASS':'unit-secret'}),patch.object(remote.subprocess,'run',return_value=SimpleNamespace(returncode=0,stdout=b'ok',stderr=b'')) as call:
   self.assertEqual(remote.jump('true')[0],0)
   args=call.call_args.args[0]
   self.assertIn('ControlMaster=auto',args)
   self.assertIn('ControlPersist=120',args)
   self.assertNotIn('unit-secret',args)

class RemoteContract(unittest.TestCase):
 def test_worker_is_native_and_isolated(self):
  s=remote_worker.worker_script('/data/cfdata/web-remote-workers/20261112T000000.000000000','NRT')
  self.assertIn('/usr/local/bin/cfdata-web',s)
  self.assertIn('-github=false',s)
  self.assertIn('-nsbspeedtest 1',s)
  self.assertIn('flock -n',s)
  self.assertIn('worker.exit',s)
  self.assertIn('native.pid',s)
  self.assertNotIn('kill -CONT',s)
 def test_launch_preflight_selects_working_transport(self):
  with patch.object(remote_worker,'jump',side_effect=[(255,b'',b'kex timeout'),(0,b'CFDATA_READY',b'')]) as call:
   host,diagnostics=remote_worker.launch_host()
   self.assertEqual(host,remote.HOSTS[1])
   self.assertIn(b'kex timeout',diagnostics)
   self.assertEqual(call.call_count,2)
   self.assertTrue(all('CFDATA_READY' in c.args[0] for c in call.call_args_list))
 def test_settings_are_forwarded(self):
  s=remote_worker.worker_script('/x','NRT',77,10)
  self.assertIn('-nsbthreads 77',s)
  self.assertIn('-nsbspeedmin 10',s)
  self.assertIn('-nsbspeedtest 1',s)
 def test_speed_limit_is_qualified_not_candidate_or_attempt_limit(self):
  s=remote_worker.worker_script('/x','NRT',7,0.1,speed_limit=1)
  self.assertIn('-nsbspeedlimit 1 ',s)
  self.assertIn('-nsbresultlimit 20001 ',s)
  self.assertIn('-nsbspeedtest 1 ',s)
  self.assertIn('-nsbqualified=false',s)
  self.assertIn('-nsbspeedmin 0.1 ',s)
  for limit in (0,20000):
   s=remote_worker.worker_script('/x','NRT',speed_limit=limit)
   self.assertIn('-nsbspeedlimit '+str(limit or 20001)+' ',s)
  self.assertIn('-nsbspeedlimit 20001 ',remote_worker.worker_script('/x',''))
 def test_exit_zero_is_preserved(self):
  self.assertEqual(remote_worker.parse_packet('STATE:0\nLOG:eA==\nNATIVE:eQo=\n'),(0,b'x',b'y\n'))
if __name__=='__main__':unittest.main()
