"""Read-only stream smoke measurement against an already running GPU stack."""
import json
import time
import urllib.request

prompt = 'Name the capital of Japan. Reply with one word.'
body = {'model': 'qwen', 'stream': True, 'messages': [{'role': 'user', 'content': prompt}]}
request = urllib.request.Request('http://localhost:18080/v1/chat/completions',
                                 json.dumps(body).encode(), {'Content-Type': 'application/json'})
events = []
start = time.monotonic()
with urllib.request.urlopen(request, timeout=60) as response:
    for line in response:
        if not line.startswith(b'data:'):
            continue
        data = line[5:].strip()
        elapsed = round((time.monotonic() - start) * 1000, 3)
        if data == b'[DONE]':
            events.append({'ms': elapsed, 'done': True})
            break
        choice = json.loads(data)['choices'][0]
        events.append({'ms': elapsed, 'content': choice['delta'].get('content', ''),
                       'finish': choice['finish_reason']})
assert events[-1].get('done') and any(event.get('content') for event in events)
print(json.dumps({'prompt': prompt, 'model': 'qwen', 'events': events}, indent=2))
