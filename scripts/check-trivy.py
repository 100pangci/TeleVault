"""Require both Go binaries and reject all HIGH and CRITICAL findings."""
import json
import sys


def check(results):
    required = {'opt/tdl/tdl', 'usr/bin/televault'}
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
            print('Blocked', target, severity, item['PkgName'], item['VulnerabilityID'])
            blocked = True
        for secret in result.get('Secrets', []):
            if secret['Severity'] in ('HIGH', 'CRITICAL'):
                print('Blocked secret finding in', target)
                blocked = True
    if required:
        print('Missing Go binary scan', sorted(required))
    return not required and not blocked


if __name__ == '__main__':
    with open(sys.argv[1], 'rb') as report:
        sys.exit(not check(json.load(report)['Results']))
