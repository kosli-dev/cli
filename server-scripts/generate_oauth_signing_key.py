#!/usr/bin/env python3

# Prints a fresh RSA JWK set for the server's OAUTH_SIGNING_KEY.
#
# Run in the server image, so the key comes from the same joserfc the server
# parses it with.

import json

from joserfc.jwk import RSAKey

key = RSAKey.generate_key(2048, {"alg": "RS256", "use": "sig"}, private=True, auto_kid=True)
print(json.dumps({"keys": [key.as_dict(private=True)]}))
