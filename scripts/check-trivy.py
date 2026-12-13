"""Gate the amd64 image on the full Trivy report. Baseline from run 49131228867."""
import datetime
import hashlib
import json
import sys

# Official tdl 0.20.4 Linux amd64 executable, after archive verification.
TDL_SHA256 = '9473ad663332f1dd2915a1a6321260beda283eff3b48516ca6a011a1e3db0c11'
EXPIRES = datetime.date(2027, 1, 13)
KNOWN = {
    'github.com/gotd/td': {54638},
    'github.com/klauspost/compress': {116591},
    'golang.org/x/net': {78661, 78669},
    'stdlib': {111943, 27145, 32280, 32281, 32283, 33811, 33814, 33818,
               39820, 39821, 39822, 39836, 42499, 42504, 56853, 56858,
               56859, 56860, 56862, 78667, 78669, 97031},
}


def check(results, digest, today):
    required = {'opt/tdl/tdl', 'usr/bin/televault'}
    allowed = set()
    if digest == TDL_SHA256 and today < EXPIRES:
        allowed = {(pkg, f'CVE-2026-{n}') for pkg, ids in KNOWN.items() for n in ids}
    blocked = False
    for result in results:
        target = result['Target'].lstrip('/')
        binary = result.get('Type') == 'gobinary'
        if binary:
            required.discard(target)
        for item in result.get('Vulnerabilities', []):
            severity = item['Severity']
            if severity not in ('HIGH', 'CRITICAL'):
                continue
            key = item['PkgName'], item['VulnerabilityID']
            if binary and target == 'opt/tdl/tdl' and severity == 'HIGH' and key in allowed:
                allowed.remove(key)
                print('Accepted until', EXPIRES, target, severity, *key)
            else:
                print('Blocked', target, severity, *key)
                blocked = True
        for secret in result.get('Secrets', []):
            if secret['Severity'] in ('HIGH', 'CRITICAL'):
                print('Blocked secret finding in', target)
                blocked = True
    if required:
        print('Missing Go binary scan', sorted(required))
    return not required and not blocked


if __name__ == '__main__':
    with open(sys.argv[1], 'rb') as report, open(sys.argv[2], 'rb') as executable:
        digest = hashlib.file_digest(executable, 'sha256').hexdigest()
        today = datetime.datetime.now(datetime.timezone.utc).date()
        sys.exit(not check(json.load(report)['Results'], digest, today))
