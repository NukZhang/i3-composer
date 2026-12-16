"""仅在本地 Compose 网络使用。首次受理后延迟回调，重试返回同一结果。"""
import hmac
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from threading import Timer
from urllib.request import Request, urlopen

auth = 'Bearer ' + os.environ['OA_TOKEN']
seen = {}

def callback(key):
    body = json.dumps(dict(requestId=key,status='APPROVED')).encode()
    req = Request('http://app:8080/webhooks/approval',body,
                  {'Content-Type':'application/json','Authorization':auth})
    with urlopen(req,timeout=5) as response:
        print('Callback',key,response.status,flush=True)

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != '/requests':
            return self.send_error(404)
        if not hmac.compare_digest(self.headers.get('Authorization',''),auth):
            return self.send_error(403)
        if self.headers.get('Transfer-Encoding','').lower()=='chunked':
            data = bytearray()
            while True:
                size=int(self.rfile.readline(128).split(b';')[0],16)
                if size==0:
                    self.rfile.readline()
                    break
                if size<0 or len(data)+size>65536:
                    return self.send_error(413)
                data.extend(self.rfile.read(size))
                self.rfile.read(2)
        else:
            length=int(self.headers.get('Content-Length','0'))
            if not 0<length<=65536:
                return self.send_error(400)
            data=self.rfile.read(length)
        value=json.loads(data)
        key = self.headers.get('Idempotency-Key')
        if not key or key != value['requestId'] or not value['subject'] or not value['projectId']:
            return self.send_error(400)
        if key in seen and seen[key]!=value:
            return self.send_error(409)
        if key not in seen:
            seen[key]=value
            Timer(2,callback,args=(key,)).start()
        self.send_response(202)
        self.end_headers()

HTTPServer(('',8090),Handler).serve_forever()
