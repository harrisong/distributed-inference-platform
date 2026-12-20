"""Run from the repository root: python3 benchmarks/experiments.py > results.json"""
import concurrent.futures as futures
import contextlib
import csv
import io
import json
import math
import os
import platform
import re
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

clock = time.monotonic
registry = '/internal/v1/workers'
chat_path = '/v1/chat/completions'


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return f'127.0.0.1:{sock.getsockname()[1]}'


def request(origin, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(origin + path, data, {'Content-Type': 'application/json'})
    try:
        return urllib.request.urlopen(req, timeout=10)
    except urllib.error.HTTPError as e:
        return e


def poll(fn, timeout=8):
    end = clock() + timeout
    while clock() < end:
        try:
            if fn():
                return
        except urllib.error.URLError:
            pass
        time.sleep(.01)
    raise RuntimeError('timed out waiting for ' + str(fn))


def payload(stream=False):
    return {'model': 'mock', 'messages': [{'role': 'user', 'content': 'hello'}], 'stream': stream}


class Stack:
    def __init__(self, directory, cleanup, *options):
        self.directory, self.cleanup = directory, cleanup
        address = port()
        self.origin = 'http://' + address
        self.gateway = self.start('gateway', '-listen', address, *options)
        poll(lambda: self.status() is not None)

    def start(self, name, *args):
        p = subprocess.Popen([os.path.join(self.directory, name), *args], stderr=subprocess.DEVNULL)
        def stop():
            if p.poll() is None:
                p.kill()
            p.wait()
        self.cleanup.callback(stop)
        return p

    def worker(self, name, delay):
        p = self.start('worker', '-gateway', self.origin, '-listen', port(), '-id', name, '-latency', delay)
        poll(lambda: self.state(name) == 'READY')
        return p

    def status(self):
        with request(self.origin, registry) as res:
            return json.load(res)

    def state(self, name):
        return next((w['state'] for w in (self.status()['workers'] or []) if w['id'] == name), None)

    def metrics(self):
        with request(self.origin, '/metrics') as res:
            return res.read().decode()

    def counts(self):
        return {w: int(n) for w, n in re.findall(r'inference_worker_seconds_count\{worker="([^"]+)"\} (\d+)', self.metrics())}

    def chat(self):
        start = clock()
        with request(self.origin, chat_path, payload()) as res:
            body = json.load(res)
            return {'status': res.status, 'latency_ms': round((clock()-start)*1000, 2),
                    'queue_us': int(res.headers.get('X-Queue-Wait-Us', 0)), 'error': body.get('error', {}).get('message')}


def failure(directory, cleanup, stack_factory=Stack):
    s = stack_factory(directory, cleanup, '-heartbeat-timeout', '4s')
    s.worker('survivor', '100ms')
    victim = s.worker('victim', '350ms')
    stop = threading.Event()
    def traffic():
        rows = []
        while not stop.is_set():
            rows.append(s.chat())
            time.sleep(.04)
        return rows
    with futures.ThreadPoolExecutor(4) as pool:
        clients = [pool.submit(traffic) for _ in range(4)]
        try:
            poll(lambda: all(w['in_flight'] for w in s.status()['workers']))
            before = s.status(); start = clock(); victim.kill(); victim.wait()
            poll(lambda: s.state('victim') == 'UNHEALTHY'); detection = clock()-start
        finally:
            stop.set()
        rows = [r for client in clients for r in client.result()]
    excluded = s.counts(); probes = [s.chat() for _ in range(8)]; after = s.counts()
    start = clock(); s.worker('victim', '350ms'); recovery = clock()-start
    restored = [s.chat() for _ in range(4)]; final = s.counts()
    assert after['victim'] == excluded['victim'] and after['survivor'] == excluded['survivor']+8
    assert final['victim'] > after['victim'] and all(r['status']==200 for r in probes+restored)
    return dict(before_kill=before, detection_and_routing_cutoff_observed_s=detection,
                during_load_statuses=dict(Counter(r['status'] for r in rows)), recovery_to_ready_s=recovery,
                counts_after_detection=excluded, counts_after_8_probes=after, counts_after_recovery=final)


def overload(directory, cleanup, stack_factory=Stack):
    s = stack_factory(directory, cleanup, '-worker-concurrency','1','-queue-capacity','3','-queue-wait','260ms')
    s.worker('bounded','180ms'); baseline=s.chat(); start=clock(); barrier=threading.Barrier(25)
    def send():
        barrier.wait(); return s.chat()
    samples=[]
    with futures.ThreadPoolExecutor(24) as pool:
        jobs=[pool.submit(send) for _ in range(24)]; barrier.wait()
        while not all(j.done() for j in jobs):
            with open(f'/proc/{s.gateway.pid}/status') as f:
                rss=int(re.search(r'VmRSS:\s+(\d+)', f.read())[1])
            samples.append([round(clock()-start,3), s.status()['queue_depth'], rss]); time.sleep(.005)
        rows=[j.result() for j in jobs]
    normal=s.chat(); elapsed=clock()-start; lat=sorted(r['latency_ms'] for r in rows)
    assert max(x[1] for x in samples)==3 and normal['status']==200 and normal['queue_us']==0
    assert {r['error'] for r in rows} >= {'queue full','queue wait expired'}
    return dict(baseline=baseline, requests=rows, sample_columns=['seconds','depth','gateway_RSS_KiB'],samples=samples,
                p95_ms=lat[math.ceil(.95*len(lat))-1],p99_ms=lat[-1],rejection_fraction=sum(r['status']==429 for r in rows)/len(rows),
                final_probe=normal,burst_start_to_normal_completion_s=elapsed,final=s.status())


def drain(directory, cleanup, stack_factory=Stack):
    s=stack_factory(directory, cleanup,'-request-deadline','600ms'); p=s.worker('drain','300ms')
    with futures.ThreadPoolExecutor() as pool:
        active=pool.submit(s.chat); poll(lambda:s.status()['workers'][0]['in_flight']==1)
        with request(s.origin,registry+'/drain/drain',{}) as res: assert res.status==204
        state=s.state('drain'); rejected=s.chat(); completed=active.result(); poll(lambda:s.state('drain')=='STOPPED')
    still_running=p.poll() is None; still_registered=s.status()['workers']; p.terminate();p.wait()
    s.worker('slow','2s')
    with futures.ThreadPoolExecutor() as pool:
        active=pool.submit(s.chat); poll(lambda:any(w['in_flight'] for w in s.status()['workers']))
        with request(s.origin,registry+'/slow/drain',{}) as res: assert res.status==204
        deadline=active.result();poll(lambda:s.state('slow')=='STOPPED')
    assert (state,rejected['status'],completed['status'],deadline['status'])==('DRAINING',503,200,504)
    return dict(state_during_active=state,completed=completed,new_request=rejected,worker_alive_after_drain=still_running,
                registry_after_drain=still_registered,manual_termination_returncode=p.returncode,long_request=deadline,
                drain_specific_timeout=False,automatic_deregistration=False)


def streaming(directory, cleanup, stack_factory=Stack, observe_open=None):
    s=stack_factory(directory, cleanup); gate=threading.Event(); backend_done=threading.Event(); mode='normal'
    class Handler(BaseHTTPRequestHandler):
        def log_message(self,*args): pass
        def do_GET(self): self.send_response(204);self.end_headers()
        def do_POST(self):
            self.rfile.read(int(self.headers['Content-Length']));self.send_response(200)
            self.send_header('Content-Type','text/event-stream');self.end_headers()
            def emit(content):
                self.wfile.write(('data: '+content+'\n\n').encode()); self.wfile.flush()
            try:
                emit(json.dumps({'choices':[{'delta':{'content':'one'}}]}));gate.wait(3)
                if mode=='broken': return
                emit(json.dumps({'choices':[{'delta':{'content':'two'}}]})); emit('[DONE]')
            except (BrokenPipeError,ConnectionResetError): pass
            finally: backend_done.set()
    server=ThreadingHTTPServer(('127.0.0.1',0),Handler);threading.Thread(target=server.serve_forever,daemon=True).start()
    cleanup.callback(server.server_close);cleanup.callback(server.shutdown)
    with request(s.origin,registry,{'id':'stream','model':'mock','streaming':True,'url':f'http://127.0.0.1:{server.server_port}'}) as res: assert res.status==204
    results={}
    for mode in ['normal','disconnect','broken']:
        gate.clear();backend_done.clear();start=clock();res=request(s.origin,chat_path,payload(True));first=res.readline().decode().strip();ttft=clock()-start
        assert 'one' in first and not backend_done.is_set();assert 'inference_active_streams 1\n' in s.metrics() and s.status()['workers'][0]['in_flight']==1
        if observe_open: observe_open()
        if mode=='disconnect':
            res.close();poll(lambda:s.status()['workers'][0]['in_flight']==0);gate.set();tail=''
        else:
            gate.set();tail=res.read().decode();res.close()
        poll(lambda:backend_done.is_set() and s.status()['workers'][0]['in_flight']==0)
        assert 'inference_active_streams 0\n' in s.metrics()
        assert mode!='normal' or ('two' in tail and tail.endswith('data: [DONE]\n\n'))
        assert mode!='broken' or '[DONE]' not in tail
        results[mode]=dict(first_content_ms=ttft*1000,first=first,tail=tail,active_during=1,active_after=0,elapsed_ms=(clock()-start)*1000)
    results['request_metrics']=[l for l in s.metrics().splitlines() if l.startswith('inference_requests_total{')];return results


if __name__=='__main__':
    result={'system':platform.platform(),'go':subprocess.check_output(['go','version'],text=True).strip()}
    with tempfile.TemporaryDirectory() as directory:
        for name in ['gateway','worker','scheduling-benchmark']:
            subprocess.run(['go','build','-o',directory+'/'+name,'./cmd/'+name],check=True)
        result['A']=[]
        for _ in range(5):
            output=subprocess.check_output([directory+'/scheduling-benchmark'],stderr=subprocess.DEVNULL,text=True)
            result['A'].append(list(csv.DictReader(io.StringIO(output))))
        for key,fn in [('B',failure),('C',overload),('D',drain),('E',streaming)]:
            with contextlib.ExitStack() as cleanup:
                result[key]=fn(directory,cleanup)
    print(json.dumps(result,indent=2))
