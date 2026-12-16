"""对独立 Compose fixtures 和模拟 OA 执行。使用项目 A，不依赖列表顺序。"""
import json, os, time, uuid
from http.cookiejar import CookieJar
from urllib.error import HTTPError
from urllib.request import build_opener, HTTPCookieProcessor, Request

base=os.environ['BASE']
if not base.startswith('http://127.0.0.1:') or not os.environ['COMPOSE_PROJECT_NAME'].startswith('pbc-fixtures-'):
    raise SystemExit('仅在本地 fixtures 运行')

def call(route,body=None,expected=200,token=None):
    headers={'Content-Type':'application/json'}
    if token:
        headers['Authorization']='Bearer '+token
    req=Request(base+route,None if body is None else json.dumps(body).encode(),headers)
    try:
        res=client.open(req,timeout=10)
    except HTTPError as error:
        res=error
    with res:
        if res.code!=expected:
            raise AssertionError((route,res.code,expected))
        if res.code==200:
            return json.load(res)

def login(account):
    global client
    client=build_opener(HTTPCookieProcessor(CookieJar()))
    call('/api/i3-session/login',dict(username=account,password=os.environ['PASS']),204)

path='/api/projects/A/approval'
login('case3')
call(path,{},403)
login('case2')
call('/api/projects/B/approval',{},404)
login('case1')
key=call(path,{})['requestId']
assert key and call(path,{})['requestId']==key
for _ in range(30):
    if call(path)['status']=='APPROVED':
        break
    time.sleep(.25)
else:
    raise AssertionError('未收到 OA 回调')
def callback(status,code,token=os.environ['OA_TOKEN'],request=key):
    call('/webhooks/approval',dict(requestId=request,status=status),code,token)
callback('APPROVED',403,'invalid')
callback('APPROVED',204)
callback('REJECTED',409)
callback('UNRECOGNIZED',400)
callback('APPROVED',404,request=str(uuid.uuid4()))
assert call(path)==dict(requestId=key,status='APPROVED')
print('OA PASS',key,'APPROVED')
