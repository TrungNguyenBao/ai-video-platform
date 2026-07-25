"""Nghe WebSocket event cua media-api trong N giay roi in ra — test tich hop P1."""
import asyncio, os, sys, json, websockets

async def main():
    url = "ws://media-api:8080/media/ws"
    hdr = {"Authorization": "Bearer " + os.environ["TOK"]}
    dur = float(sys.argv[1]) if len(sys.argv) > 1 else 60
    async with websockets.connect(url, additional_headers=hdr) as ws:
        print("CONNECTED", flush=True)
        end = asyncio.get_event_loop().time() + dur
        while True:
            left = end - asyncio.get_event_loop().time()
            if left <= 0: break
            try:
                m = await asyncio.wait_for(ws.recv(), timeout=left)
                e = json.loads(m)
                print("EVENT %s %s %s" % (e["event"], e["cameraId"], e["timestamp"]), flush=True)
            except asyncio.TimeoutError:
                break

asyncio.run(main())
