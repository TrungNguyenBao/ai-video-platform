"""Mint JWT ky bang private key Control Plane — dung cho test tich hop P1."""
import sys, time, jwt

key = open('/secrets/control-plane-private.pem').read()
mode = sys.argv[1] if len(sys.argv) > 1 else 'valid'

claims = {'sub': 'control-plane-test', 'iss': 'https://control.retail.local',
          'aud': 'media-platform', 'exp': int(time.time()) + 3600}
if mode == 'expired':   claims['exp'] = int(time.time()) - 60
elif mode == 'badiss':  claims['iss'] = 'https://evil.local'
elif mode == 'badaud':  claims['aud'] = 'other-service'
print(jwt.encode(claims, key, algorithm='RS256'))
