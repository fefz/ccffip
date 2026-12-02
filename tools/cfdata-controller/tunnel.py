#!/usr/bin/env python3
"""Provision via bounded Python HTTPS; feed official cloudflared locally.
Avoid cloudflared's fixed 15-second provisioning timeout. Never log credentials.
"""
import http.server,json,os,re,secrets,signal,subprocess,sys,threading,time,urllib.request,uuid
from pathlib import Path
seed=Path('/var/lib/cfdata-controller-tunnel/provision-once.json')
if seed.exists():
 data=json.loads(seed.read_text());seed.unlink()
else:
 data=None
 for attempt in range(3):
  try:
   request=urllib.request.Request('https://api.trycloudflare.com/tunnel',data=b'',headers={'Content-Type':'application/json','User-Agent':'cloudflared/2026.2.0'})
   with urllib.request.urlopen(request,timeout=60) as response:data=json.load(response)
   uuid.UUID(data['result']['id']);break
  except Exception as e:
   print('Quick Tunnel provisioning attempt failed:',type(e).__name__,flush=True);time.sleep(5)
 if not data:sys.exit(1)
uuid.UUID(data['result']['id'])
body=json.dumps(data).encode();nonce=secrets.token_hex(24)
class Provision(http.server.BaseHTTPRequestHandler):
 def do_POST(self):
  if self.path!='/'+nonce+'/tunnel':self.send_error(404);return
  self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(body)));self.end_headers();self.wfile.write(body)
 def log_message(self,*_):pass
server=http.server.HTTPServer(('127.0.0.1',0),Provision)
threading.Thread(target=server.serve_forever,daemon=True).start()
p=subprocess.Popen(['/usr/local/bin/cloudflared','tunnel','--no-autoupdate','--protocol','http2','--quick-service','http://127.0.0.1:'+str(server.server_port)+'/'+nonce,'--url','http://127.0.0.1:18091'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,bufsize=1)
def stop(*_):p.terminate()
signal.signal(signal.SIGTERM,stop);signal.signal(signal.SIGINT,stop)
for line in p.stdout:
 print(line.rstrip(),flush=True)
 m=re.search(r'https://([a-z0-9-]+\.trycloudflare\.com)',line)
 if m and m.group(1)!='api.trycloudflare.com':
  Path('/var/lib/cfdata-controller-tunnel/public-host').write_text(m.group(1));print('PUBLIC_URL=https://'+m.group(1),flush=True)
sys.exit(p.wait())
