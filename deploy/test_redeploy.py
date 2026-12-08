"""Exercise the release script with a fake Docker daemon and health endpoint."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('redeploy.sh')
OLD = 'sha256:' + 'a' * 64
NEW = 'sha256:' + 'b' * 64
STALE = 'sha256:' + 'c' * 64
CONFIG = 'd' * 64
REFERENCE = 'localhost:5000/im-app/api:production'

DOCKER = '''
import json, os, sys
from pathlib import Path

path = Path(os.environ['FAKE_DOCKER_STATE'])
state = json.loads(path.read_text())
args = sys.argv[1:]

def save():
    path.write_text(json.dumps(state))

if args[0] == 'compose' and 'config' in args:
    if '--hash' in args:
        print('api ' + state['resolved_hash'])
    else:
        env = dict.fromkeys('OSS_BUCKET OSS_ACCESS_KEY_ID OSS_ACCESS_KEY_SECRET OSS_PUBLIC_BASE_URL OSS_MEDIA_SIGNING_KEY GROUP_RETENTION_ADAPTER_URL GROUP_RETENTION_ADAPTER_KEY'.split(), 'dummy')
        env['MIGRATIONS_MODE'] = state['migrations_mode']
        if 'e2ee_pilot_enabled' in state:
            env['E2EE_PILOT_ENABLED'] = state['e2ee_pilot_enabled']
        print(json.dumps({'services': {'api': {'container_name': 'im-app-api', 'image': state['reference'], 'environment': env}}}))
elif args[0] == 'inspect':
    fmt = args[2]
    if fmt == '{{.Image}}':
        print(state['running'])
    elif 'config-hash' in fmt:
        print(state['live_hash'])
    elif fmt == '{{.State.Health.Status}}':
        print('unhealthy' if state['running'] == state['bad_health'] else 'healthy')
    else:
        sys.exit(f'unexpected format {fmt}')
elif args[:2] == ['image', 'inspect']:
    image = args[-1]
    if image.startswith('sha256:'):
        print(image)
    else:
        print(state['tags'][image])
elif args[0] == 'build':
    state['tags'][args[args.index('-t') + 1]] = state['build_image']
    save()
elif args[0] == 'tag':
    state['tags'][args[2]] = args[1]
    save()
elif args[0] == 'compose' and 'up' in args:
    up = args[args.index('up') + 1:]
    if up != ['-d', '--no-deps', '--no-build', '--pull', 'never', '--force-recreate', 'api']:
        sys.exit(f'unexpected deploy arguments {up}')
    image = state['tags'][state['reference']]
    state['attempts'].append(image)
    save()
    if image == state['fail_up']:
        sys.exit(1)
    state['running'] = image
    save()
else:
    sys.exit(f'unexpected docker command {args}')
'''


class RedeployTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        self.state_file = self.root / 'docker-state.json'
        self.state = {
            'reference': REFERENCE,
            'running': OLD,
            'build_image': NEW,
            'live_hash': CONFIG,
            'resolved_hash': CONFIG,
            'migrations_mode': 'verify',
            # The configured tag has drifted from what the API actually runs.
            'tags': {REFERENCE: STALE},
            'attempts': [],
            'fail_up': '',
            'bad_health': '',
        }
        self.save_state()
        self.command('docker', '#!' + shutil.which('python3') + '\n' + DOCKER)
        self.command('curl', '#!/bin/sh\nprintf 200\n')
        self.command('sleep', '#!/bin/sh\nexit 0\n')
        self.command('id', '#!/bin/sh\nprintf 0\n')
        if not shutil.which('flock'):
            self.command('flock', '#!/bin/sh\nexit 0\n')
        (self.root / 'Dockerfile').touch()
        self.env = {
            **os.environ,
            'PATH': str(self.bin) + os.pathsep + os.environ['PATH'],
            'FAKE_DOCKER_STATE': str(self.state_file),
            'REDEPLOY_SOURCE': str(self.root),
            'REDEPLOY_COMPOSE_DIR': str(self.root),
            'REDEPLOY_STATE_DIR': str(self.root / 'release-state'),
        }

    def command(self, name, source):
        path = self.bin / name
        path.write_text(source)
        path.chmod(0o700)

    def save_state(self):
        self.state_file.write_text(json.dumps(self.state))

    def release(self, *args, code=0):
        result = subprocess.run(['bash', str(SCRIPT), *args], env=self.env, capture_output=True, text=True, timeout=25)
        self.assertEqual(result.returncode, code, result.stdout + result.stderr)
        self.state = json.loads(self.state_file.read_text())
        return result.stdout + result.stderr

    def test_manual_rollback_restores_running_image_even_if_its_tag_drifted(self):
        self.release('--force')
        self.assertEqual(self.state['running'], NEW)
        self.release('--rollback')
        self.release('--rollback')
        self.assertEqual(self.state['attempts'], [NEW, OLD])
        self.assertEqual(self.state['tags'][REFERENCE], OLD)
        self.assertTrue(any(tag.startswith('localhost:5000/im-app/api:rollback-') and image == OLD
                            for tag, image in self.state['tags'].items()))

    def test_health_failure_rolls_back_and_reports_candidate_failure(self):
        self.state['bad_health'] = NEW
        self.save_state()
        self.assertIn('Previous API restored and healthy', self.release('--force', code=4))
        self.assertEqual(self.state['attempts'], [NEW, OLD])
        self.assertEqual(self.state['running'], OLD)

    def test_compose_up_failure_also_rolls_back(self):
        self.state['fail_up'] = NEW
        self.save_state()
        self.release('--force', code=4)
        self.assertEqual(self.state['attempts'], [NEW, OLD])

    def test_wrong_compose_inputs_or_migration_mode_block_release(self):
        self.state['resolved_hash'] = 'e' * 64
        self.save_state()
        self.assertIn('Compose inputs differ', self.release('--force', code=1))
        self.state['resolved_hash'] = CONFIG
        self.state['migrations_mode'] = 'apply'
        self.save_state()
        self.assertIn('MIGRATIONS_MODE=verify', self.release('--check', code=1))
        self.assertEqual(self.state['attempts'], [])
        self.assertEqual(self.state['tags'], {REFERENCE: STALE})

    def test_do_not_rollback_a_different_release(self):
        self.release('--force')
        self.state['running'] = STALE
        self.save_state()
        self.assertIn('a different release is running', self.release('--rollback', code=1))
        self.assertEqual(self.state['attempts'], [NEW])

    def test_check_does_not_write_release_state(self):
        self.release('--check')
        self.assertEqual(self.state['attempts'], [])
        self.assertFalse(Path(self.env['REDEPLOY_STATE_DIR']).exists())

    def test_compatibility_release_requires_closed_e2ee_pilot(self):
        self.release('--check', '--require-e2ee-off')
        for value in ('true', '1', 'typo'):
            self.state['e2ee_pilot_enabled'] = value
            self.save_state()
            self.assertIn('requires E2EE_PILOT_ENABLED=false', self.release('--force', '--require-e2ee-off', code=1))
            self.assertEqual(self.state['attempts'], [])
            self.assertFalse(Path(self.env['REDEPLOY_STATE_DIR']).exists())
        self.state['e2ee_pilot_enabled'] = 'false'
        self.save_state()
        self.release('--force', '--require-e2ee-off')
        self.assertEqual(self.state['attempts'], [NEW])


if __name__ == '__main__':
    unittest.main()
