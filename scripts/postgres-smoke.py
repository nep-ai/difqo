from base64 import b64encode
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from datetime import datetime
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
from uuid import uuid4
import json
import os
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

urllib.request.install_opener(urllib.request.build_opener(urllib.request.ProxyHandler({})))

if len(sys.argv) != 2 or not os.environ.get('DIFQO_DATABASE_URL'):
    raise SystemExit('Usage: DIFQO_DATABASE_URL=<fresh migrated database> python3 scripts/postgres-smoke.py <difqo binary>')

binary = str(Path(sys.argv[1]).resolve())

def run(*args):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE, text=True, timeout=15).stdout

with TemporaryDirectory(prefix='difqo-smoke-') as scratch:
    fixture = Path(scratch) / 'fixture'
    fixture.mkdir()
    run('git', '-C', fixture, 'init', '-q', '--template=')
    run('git', '-C', fixture, '-c', 'user.name=Difqo Smoke',
        '-c', 'user.email=smoke@example.invalid', '-c', 'commit.gpgSign=false',
        'commit', '--allow-empty', '-qm', 'Synthetic fixture')
    expected = run('git', '-C', fixture, 'rev-parse', '--verify', 'HEAD').strip()
    artifacts = Path(scratch) / 'artifacts'
    artifacts.mkdir(mode=0o700)

    projects = []
    for project in ('reports', 'billing', 'inventory'):
        checkout = Path(scratch) / project
        checkout.mkdir()
        run('git', '-C', checkout, 'init', '-q', '--template=')
        filename = f'{project}-only.txt'
        (checkout / filename).write_text(project)
        run('git', '-C', checkout, 'add', '--', filename)
        run('git', '-C', checkout, '-c', 'user.name=Difqo Smoke',
            '-c', 'user.email=smoke@example.invalid', '-c', 'commit.gpgSign=false',
            'commit', '-qm', 'Synthetic project snapshot')
        projects.append({'id': project, 'name': f'Sample {project.title()}', 'checkout': str(checkout),
                         'binding_version': '1'})
    catalog = Path(scratch) / 'projects.json'
    catalog.write_text(json.dumps(projects))

    with closing(socket.socket()) as reserved:
        reserved.bind(('127.0.0.1', 0))
        port = str(reserved.getsockname()[1])

    def api(path, method='GET', body=None, headers=None, timeout=2):
        request = urllib.request.Request(
            f'http://127.0.0.1:{port}{path}',
            data=None if body is None else json.dumps(body).encode(),
            method=method,
            headers=headers or {'Content-Type': 'application/json'},
        )
        try:
            with urllib.request.urlopen(request, timeout=timeout) as res:
                body = res.read()
                return res.status, json.loads(body) if body else None
        except urllib.error.HTTPError as error:
            return error.code, None

    runtime = os.environ.get('DIFQO_SMOKE_CONTAINER_RUNTIME', 'docker')

    def start():
        server = subprocess.Popen([binary, 'server', '-port', port, '-artifacts', artifacts,
                                   '-container-runtime', runtime, '-projects', catalog])
        for _ in range(300):
            try:
                if api('/tasks/1')[0] in (200, 404):
                    return server
            except OSError:
                if server.poll() is not None:
                    raise RuntimeError('Server exited early')
                time.sleep(0.05)
        server.terminate()
        server.wait(timeout=5)
        raise RuntimeError('Server readiness timed out')

    def expire(attempt):
        # Advance this fixture past its deadline without waiting on wall time.
        run('psql', '-X', os.environ['DIFQO_DATABASE_URL'], '-v', 'ON_ERROR_STOP=1',
            '-c', 'UPDATE attempts SET lease_expires_at = clock_timestamp() '
            f"WHERE id = {int(attempt['id'])}")

    def propose(action='create', specialist=0, revision=0, scope=('reports', 'billing'), **fields):
        draft = {'id': str(uuid4()), 'action': action, 'specialist_id': specialist,
                 'base_revision': revision, 'name': 'Coverage reviewer', 'purpose': 'Review test coverage',
                 'output': 'Coverage findings', 'projects': scope} | fields
        status, proposal = api('/specialist-proposals', 'POST', draft)
        assert status == 201, (status, draft)
        return draft, proposal

    def decide(proposal, outcome='approve', **fields):
        return api(f"/specialist-proposals/{proposal['id']}/decision", 'POST', {'outcome': outcome} | fields)

    def eligible(specialist, project):
        status, body = api(f'/specialists/{specialist}/eligibility?project={project}')
        assert status == 200
        return body['eligible']

    def specialist_state():
        status, body = api('/specialists')
        assert status == 200
        return body

    def run_input(specialist, revision, project):
        return {'request_id': str(uuid4()), 'goal': f'Review {project["id"]} snapshot', 'specialist_id': specialist,
                'revision': revision, 'project': project['id'], 'binding': project['binding']}

    def claim_project(project):
        return api('/specialist-runs/claim', 'POST', {'project': project['id'], 'binding': project['binding']})

    def run_project_worker(project):
        entry = next(entry for entry in projects if entry['id'] == project)
        run(binary, 'worker', '-port', port, '-repo', entry['checkout'], '-project', project,
            '-binding-version', entry['binding_version'])

    def run_history(task):
        status, history = api(f'/specialist-runs/{task["id"]}/attempts')
        assert status == 200
        return history

    server = start()
    try:
        assert api('/tasks') == (200, [])
        assert [project['id'] for project in specialist_state()['projects']] == ['reports', 'billing', 'inventory']
        _, declined = propose(name='Declined')
        assert decide(declined, 'decline')[0] == 200
        assert specialist_state()['specialists'] == []
        draft, proposal = propose()
        assert api('/specialist-proposals', 'POST', draft | {'id': str(uuid4()), 'report': 'unsupported'})[0] == 400
        assert api('/specialist-proposals', 'POST', draft) == (201, proposal)
        assert api('/specialist-proposals', 'POST', draft | {'name': 'Changed content'})[0] == 409
        assert api('/specialist-proposals', 'POST', draft | {'id': str(uuid4()), 'projects': ['unknown']})[0] == 400
        assert decide(proposal, projects=['inventory'])[0] == 400
        status, approval = decide(proposal)
        assert status == 200
        specialist = approval['specialist_id']
        assert decide(proposal) == (200, approval)
        assert eligible(specialist, 'reports') and eligible(specialist, 'billing')
        assert not eligible(specialist, 'inventory')
        assert api('/tasks') == (200, [])
        server.terminate()
        server.wait(timeout=5)
        server = start()
        current, = specialist_state()['specialists']
        assert current['id'] == specialist and current['revision'] == 1
        assert eligible(specialist, 'reports') and eligible(specialist, 'billing')
        assert not eligible(specialist, 'inventory')

        reports, billing, inventory = specialist_state()['projects']
        assert api('/specialist-projects') == (200, [reports, billing, inventory])
        for project in (reports, billing, inventory):
            path = f'/project-decision?project={project["id"]}&binding={project["binding"]}'
            assert api(path, 'POST', {'body': f'{project["id"]}-decision-v1'})[0] == 201
        assert api('/project-decision') == (204, None)
        assert api('/project-decision?project=reports&binding=wrong', 'POST', {'body': 'Reject stale binding'})[0] == 409
        assert api('/specialist-runs', 'POST', run_input(specialist, 1, inventory))[0] == 403
        assert api('/tasks') == (200, [])
        started = {}
        for project in (reports, billing):
            payload = run_input(specialist, 1, project)
            status, task = api('/specialist-runs', 'POST', payload)
            assert status == 201, status
            assert api('/specialist-runs', 'POST', payload) == (201, task)
            assert api('/specialist-runs', 'POST', payload | {'goal': 'Different goal'})[0] == 409
            assert task['specialist_run']['specialist_id'] == specialist
            assert task['specialist_run']['revision'] == 1
            assert task['specialist_run']['project'] == project
            assert task['decision']['body'] == f'{project["id"]}-decision-v1'
            started[project['id']] = task
        assert api('/tasks/claim', 'POST', {}) == (204, None)
        assert claim_project(inventory) == (204, None)
        assert api('/specialist-runs/claim', 'POST', {'project': 'reports', 'binding': billing['binding']})[0] == 403
        status, interrupted_run = claim_project(reports)
        assert status == 200 and interrupted_run['id'] == started['reports']['id']
        expire(interrupted_run['attempt'])
        assert api(f'/project-decision?project=reports&binding={reports["binding"]}',
                   'POST', {'body': 'reports-decision-v2'})[0] == 201
        for project in (reports, billing):
            run_project_worker(project['id'])
            task = started[project['id']]
            history = run_history(task)
            expected_statuses = ['interrupted', 'completed'] if project == reports else ['completed']
            assert [attempt['status'] for attempt in history['attempts']] == expected_statuses, history
            output = history['attempts'][-1]['result']['output']
            assert f'{project["id"]}-only.txt' in output and f'{project["id"]}-decision-v1' in output
            assert 'Changes in the selected commit:' in output and 'Tracked files in this snapshot:' in output
            for other in ('reports', 'billing', 'inventory'):
                if other != project['id']:
                    assert f'{other}-only.txt' not in output and f'{other}-decision-v1' not in output
            assert 'reports-decision-v2' not in output
        status, revoked_run = api('/specialist-runs', 'POST', run_input(specialist, 1, billing))
        assert status == 201
        status, retained_run = api('/specialist-runs', 'POST', run_input(specialist, 1, reports))
        assert status == 201

        _, revise = propose('update', specialist, 1, scope=['inventory'])
        assert not eligible(specialist, 'inventory')
        assert decide(revise, 'revise')[0] == 200
        assert decide(revise)[0] == 409
        _, first = propose('update', specialist, 1, scope=['reports', 'inventory'], purpose='New specialist purpose', report='inventory')
        _, second = propose('update', specialist, 1, scope=['reports', 'inventory'], purpose='New specialist purpose', report='inventory')
        with ThreadPoolExecutor(max_workers=2) as pool:
            outcomes = list(pool.map(decide, [first, second]))
        assert sorted(status for status, _ in outcomes) == [200, 409]
        assert specialist_state()['specialists'][0]['revision'] == 2
        assert eligible(specialist, 'reports') and eligible(specialist, 'inventory')
        assert not eligible(specialist, 'billing')
        assert any(p['outcome'] == 'stale' for p in specialist_state()['proposals'])

        assert claim_project(billing) == (204, None)
        assert run_history(revoked_run) == {'claimable': False, 'attempts': []}
        run_project_worker('reports')
        retained, = run_history(retained_run)['attempts']
        assert retained['status'] == 'completed'
        assert 'Specialist purpose: Review test coverage' in retained['result']['output']
        assert 'New specialist purpose' not in retained['result']['output']
        assert 'Changes in the selected commit:' in retained['result']['output']
        status, inventory_only = api('/specialist-runs', 'POST', run_input(specialist, 2, reports))
        assert status == 201 and inventory_only['specialist_run']['report'] == 'inventory'
        run_project_worker('reports')
        inventory_result, = run_history(inventory_only)['attempts']
        output = inventory_result['result']['output']
        assert inventory_result['status'] == 'completed'
        assert 'Tracked files in this snapshot:' in output and 'reports-only.txt' in output
        assert 'Changes in the selected commit:' not in output

        assert api('/specialist-runs', 'POST', run_input(specialist, 1, reports))[0] == 403
        status, rebound_run = api('/specialist-runs', 'POST', run_input(specialist, 2, reports))
        assert status == 201
        status, disabled_run = api('/specialist-runs', 'POST', run_input(specialist, 2, inventory))
        assert status == 201

        _, stale_binding = propose('update', specialist, 2)
        server.terminate()
        server.wait(timeout=5)
        projects[0]['binding_version'] = '2'
        catalog.write_text(json.dumps(projects))
        server = start()
        assert not eligible(specialist, 'reports')
        assert eligible(specialist, 'inventory')
        assert decide(stale_binding)[0] == 409
        assert claim_project(reports)[0] == 403
        assert run_history(rebound_run) == {'claimable': False, 'attempts': []}
        _, cancel = propose('disable', specialist, 2)
        assert decide(cancel, 'decline')[0] == 200
        assert eligible(specialist, 'inventory')
        _, pending_update = propose('update', specialist, 2)
        _, disable = propose('disable', specialist, 2)
        assert decide(disable)[0] == 200
        assert decide(pending_update)[0] == 409
        server.terminate()
        server.wait(timeout=5)
        server = start()
        state = specialist_state()
        assert not state['specialists'][0]['enabled']
        assert not any(eligible(specialist, p['id']) for p in projects)
        assert sum(p['outcome'] == 'approve' and p['action'] != 'disable' for p in state['proposals']) == 2
        assert claim_project(inventory) == (204, None)
        assert run_history(disabled_run) == {'claimable': False, 'attempts': []}
        assert len(run_history(started['reports'])['attempts']) == 2
        print('Specialist run smoke passed: project-isolated results, pinned decisions and revisions, denied dispatch, and retry history')
        print('Specialist smoke passed: scoped eligibility, revision conflicts, rebinding, disable, and restart')
        assert api('/tasks', 'POST', {'goal': '  '})[0] == 400
        assert api('/tasks', 'POST', {'goal': 'Reject cross-origin dispatch'}, headers={
            'Content-Type': 'application/json', 'Sec-Fetch-Site': 'cross-site',
        })[0] == 403
        assert api('/tasks/1', headers={'Host': 'untrusted.invalid'})[0] == 400
        status, task = api('/tasks', 'POST', {'goal': 'Record fixture revision'})
        assert status == 201 and 'attempt' not in task
        run(binary, 'worker', '-port', port, '-repo', fixture)
        status, completed = api(f"/tasks/{task['id']}")
        assert status == 200
        result = {'exit_code': 0, 'output': expected}
        assert completed['attempt']['result'] == result
        recent_status, recent = api('/tasks')
        assert recent_status == 200
        assert [task for task in recent if 'specialist_run' not in task] == [completed]
        assert api(f"/tasks/{task['id']}/evidence/change.diff")[0] == 404
        path = f"/attempts/{completed['attempt']['id']}/result"
        assert api(path, 'PUT', result)[0] == 204
        assert api(path, 'PUT', {'exit_code': 1, 'output': 'conflict'})[0] == 409
        assert api('/tasks/claim', 'POST', {})[0] == 204

        status, concurrent = api('/tasks', 'POST', {'goal': 'Concurrent claim'})
        assert status == 201
        with ThreadPoolExecutor(max_workers=12) as clients:
            claims = list(clients.map(lambda _: api('/tasks/claim', 'POST', {}), range(12)))
        assert sorted(status for status, _ in claims) == [200] + [204] * 11, claims
        winner = next(task for status, task in claims if status == 200)
        assert winner['id'] == concurrent['id']
        assert api(f"/attempts/{winner['attempt']['id']}/result", 'PUT', result)[0] == 204

        status, failed = api('/tasks', 'POST', {'goal': 'Check an unavailable checkout'})
        assert status == 201
        run(binary, 'worker', '-port', port, '-repo', fixture / 'missing')
        assert api(f"/tasks/{failed['id']}")[1]['attempt']['result']['exit_code'] != 0

        status, interrupted = api('/tasks', 'POST', {'goal': 'Recover an interrupted worker'})
        assert status == 201
        interrupted_path = f"/tasks/{interrupted['id']}"
        slow_git = Path(scratch) / 'git'
        slow_git.write_text('#!/bin/sh\nexec sleep 60\n')
        slow_git.chmod(0o700)
        worker = subprocess.Popen([binary, 'worker', '-port', port, '-repo', fixture],
                                  env={**os.environ, 'PATH': f"{scratch}{os.pathsep}{os.environ['PATH']}"},
                                  start_new_session=True)
        try:
            for _ in range(100):
                status, claimed = api(interrupted_path)
                if status == 200 and claimed['status'] == 'claimed':
                    break
                assert worker.poll() is None, 'Worker exited before claiming'
                time.sleep(0.02)
            else:
                raise AssertionError('Worker did not claim the task')
        finally:
            if worker.poll() is None:
                os.killpg(worker.pid, signal.SIGKILL)
            worker.wait(timeout=5)

        original = claimed['attempt']
        original_path = f"/attempts/{original['id']}"
        assert original['number'] == 1
        assert api('/tasks/claim', 'POST', {})[0] == 204
        assert api(original_path + '/renew', 'POST', {})[0] == 204
        renewed = api(interrupted_path)[1]['attempt']
        assert datetime.fromisoformat(renewed['lease_expires_at']) > datetime.fromisoformat(original['lease_expires_at'])
        expire(renewed)
        assert api(interrupted_path)[1]['status'] == 'queued'
        assert api(original_path + '/renew', 'POST', {})[0] == 409
        assert api(original_path + '/result', 'PUT', result)[0] == 409

        with ThreadPoolExecutor(max_workers=12) as clients:
            reclaims = list(clients.map(lambda _: api('/tasks/claim', 'POST', {}), range(12)))
        assert sorted(status for status, _ in reclaims) == [200] + [204] * 11, reclaims
        reclaimed = next(task for status, task in reclaims if status == 200)
        replacement = reclaimed['attempt']
        assert reclaimed['id'] == interrupted['id']
        assert replacement['number'] == 2 and replacement['id'] != original['id']
        replacement_path = f"/attempts/{replacement['id']}"
        assert api(original_path + '/result', 'PUT', result)[0] == 409
        assert api(replacement_path + '/result', 'PUT', result)[0] == 204
        assert api(original_path + '/result', 'PUT', result)[0] == 409
        recovered = api(interrupted_path)[1]
        assert recovered['status'] == 'completed' and recovered['attempt']['result'] == result

        status, abandoned = api('/tasks', 'POST', {'goal': 'Exhaust the retry budget'})
        assert status == 201
        for number in (1, 2, 3):
            status, attempt_task = api('/tasks/claim', 'POST', {})
            assert status == 200 and attempt_task['id'] == abandoned['id']
            assert attempt_task['attempt']['number'] == number
            expire(attempt_task['attempt'])
        abandoned_path = f"/tasks/{abandoned['id']}"
        exhausted = api(abandoned_path)[1]
        assert exhausted['status'] == 'exhausted' and 'result' not in exhausted['attempt']
        assert api('/tasks/claim', 'POST', {})[0] == 204

        server.terminate()
        server.wait(timeout=5)
        server = start()
        assert api(f"/tasks/{task['id']}")[1] == completed
        assert api(interrupted_path)[1] == recovered
        assert api(abandoned_path)[1] == exhausted
        print('Local smoke passed: fixed checks, exclusive claims, renewable leases, interrupted worker recovery, stale results, retry exhaustion, and restart persistence')

        if os.environ.get('DIFQO_SMOKE_CODEX') == '1':
            runtime_options = ['-container-runtime', runtime]
            if os.environ.get('DIFQO_SMOKE_SELINUX_LABEL_DISABLE') == '1':
                runtime_options.append('-container-selinux-label-disable')
            auth_home = Path(scratch) / 'codex-home'
            auth_home.mkdir(mode=0o700)
            greeting = fixture / 'greeting.txt'
            greeting.write_text('before\n')
            run('git', '-C', fixture, 'add', 'greeting.txt')
            run('git', '-C', fixture, '-c', 'user.name=Difqo Smoke',
                '-c', 'user.email=smoke@example.invalid', '-c', 'commit.gpgSign=false',
                'commit', '-qm', 'Add fixture greeting')

            assert api('/project-decision') == (204, None)
            assert api('/project-decision', 'POST', {'body': ' '})[0] == 400
            _, decision = api('/project-decision', 'POST', {'body': 'Use the line after in greeting.txt.'})
            assert api('/project-decision') == (200, decision)
            base = run('git', '-C', fixture, 'rev-parse', 'HEAD').strip()
            check = ('test "$(git rev-parse HEAD)" != ' + base +
                     ' && test "$(cat greeting.txt)" = after && test "$(cat untracked.txt)" = "new file"'
                     ' && test ! -e /codex-home && git rev-parse HEAD')

            def worker_args(image, command):
                return [binary, 'worker', '-port', port, '-repo', fixture,
                        '-codex-image', image, '-codex-home', auth_home, '-artifacts', artifacts,
                        '-check', command]

            def containers():
                return run(runtime, 'ps', '-a', '--filter', 'name=difqo-', '-q').splitlines()

            def run_codex(image, command=check, verify_preflight=False):
                status, submitted = api('/tasks', 'POST', {
                    'goal': 'Replace the fixture greeting',
                    'attachments': [
                        {'name': 'note.txt', 'data': b64encode(b'Synthetic fixture context.').decode()},
                        {'name': 'screenshot.png', 'data': 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aWQ0AAAAASUVORK5CYII='},
                    ],
                })
                assert status == 201
                path = f"/tasks/{submitted['id']}"
                if verify_preflight:
                    rejected = subprocess.run(
                        worker_args('difqo-smoke-image-does-not-exist:missing', command) + runtime_options,
                        capture_output=True, text=True, timeout=45,
                    )
                    assert rejected.returncode != 0 and 'unavailable locally' in rejected.stderr, rejected.stderr
                    assert api(path) == (200, submitted)
                before = set(containers())
                subprocess.run(worker_args(image, command) + runtime_options, check=True, timeout=90)
                assert set(containers()) <= before
                status, task = api(path)
                assert status == 200
                return task

            blocked = run_codex('difqo-codex:0.171.0', verify_preflight=True)
            assert blocked['status'] == 'blocked', blocked
            assert blocked['attempt']['result'] == {
                'exit_code': 125, 'output': 'Codex sign-in required', 'blocked': True,
            }
            assert list(artifacts.iterdir()) == []

            fixture_image = os.environ.get('DIFQO_SMOKE_FIXTURE_IMAGE', 'difqo-codex-smoke')
            failed_check = run_codex(fixture_image, 'exit 7')
            executed = run_codex(fixture_image)
            assert executed['status'] == 'completed'
            outcome = executed['attempt']['result']
            assert outcome['exit_code'] == 0, outcome
            artifact_ref = outcome['artifacts']
            evidence = artifacts / artifact_ref
            patch = (evidence / 'change.diff').read_text()
            assert '-before\n+after\n' in patch and '+new file\n' in patch
            snapshot = outcome['snapshot']
            candidate = snapshot['candidate']
            assert candidate != base
            assert run('git', '-C', evidence / 'base.git', 'rev-parse', f'{candidate}^').strip() == base
            assert (evidence / 'check.log').read_text() == candidate + '\n'
            evidence_url = f"http://127.0.0.1:{port}/tasks/{executed['id']}/evidence/"
            with urllib.request.urlopen(evidence_url + 'change.diff', timeout=2) as response:
                assert response.read().decode() == patch
                assert response.headers.get_content_type() == 'text/plain'
            with urllib.request.urlopen(evidence_url + 'check.log', timeout=2) as response:
                assert response.read().decode() == candidate + '\n'
            assert api(f"/tasks/{executed['id']}/evidence/auth.json")[0] == 404
            assert greeting.read_text() == 'before\n' and not (fixture / 'untracked.txt').exists()
            assert not (evidence / 'workspace').exists()
            assert not (evidence / 'check-workspace').exists()
            assert executed['decision'] == decision
            assert snapshot['base'] == base and snapshot['command'] == check
            image_id = run(runtime, 'image', 'inspect', '--format', '{{.Id}}', fixture_image).strip()
            assert snapshot['image'] == 'sha256:' + image_id.removeprefix('sha256:')
            assert snapshot['patch_sha256'] == sha256(patch.encode()).hexdigest()

            assert api('/project-decision', 'POST', {'body': 'Use a newer decision for future goals.'})[0] == 201
            assert api(f"/tasks/{executed['id']}")[1]['decision'] == decision

            # Move HEAD and leave a dirty file. Review must read neither from the source checkout.
            run('git', '-C', fixture, '-c', 'user.name=Difqo Smoke',
                '-c', 'user.email=smoke@example.invalid', '-c', 'commit.gpgSign=false',
                'commit', '--allow-empty', '-qm', 'Advance the source checkout')
            before_review = set(containers())
            current_head = run('git', '-C', fixture, 'rev-parse', 'HEAD')
            greeting.write_text('unsaved source change\n')
            original_status = run('git', '-C', fixture, 'status', '--porcelain')

            failed_path = f"/tasks/{failed_check['id']}/review"
            failed_identity = {'patch_sha256': failed_check['attempt']['result']['snapshot']['patch_sha256']}
            assert api(failed_path + '/rerun', 'POST', failed_identity, timeout=55)[0] == 204
            failed_rerun = api(failed_path)[1]['check']
            assert failed_rerun['status'] == 'failed' and failed_rerun['exit_code'] == 7
            assert api(failed_path + '/approve', 'POST', {**failed_identity, 'check_id': failed_rerun['id']})[0] == 409

            review_path = f"/tasks/{executed['id']}/review"
            identity = {'patch_sha256': snapshot['patch_sha256']}
            assert api(review_path) == (200, {'patch_available': True})
            assert api(review_path + '/approve', 'POST', identity)[0] == 409
            assert api(review_path + '/rerun', 'POST', {'patch_sha256': 'changed'})[0] == 409
            assert api(review_path + '/rerun', 'POST', identity, timeout=55)[0] == 204
            passed = api(review_path)[1]['check']
            assert passed['status'] == 'passed' and passed['output'] == candidate + '\n'

            # An interrupted newer check cannot fall back to a previous pass.
            attempt_id = int(executed['attempt']['id'])
            run('psql', '-X', os.environ['DIFQO_DATABASE_URL'], '-v', 'ON_ERROR_STOP=1',
                '-c', f"INSERT INTO review_checks (attempt_id) VALUES ({attempt_id})")
            assert api(review_path)[1]['check']['status'] == 'running'
            assert api(review_path + '/rerun', 'POST', identity)[0] == 409
            assert api(review_path + '/approve', 'POST', {**identity, 'check_id': passed['id']})[0] == 409
            run('psql', '-X', os.environ['DIFQO_DATABASE_URL'], '-v', 'ON_ERROR_STOP=1',
                '-c', f"UPDATE review_checks SET started_at = clock_timestamp() - interval '61 seconds' "
                      f'WHERE attempt_id = {attempt_id} AND completed_at IS NULL')
            assert api(review_path)[1]['check']['status'] == 'interrupted'
            assert api(review_path + '/approve', 'POST', {**identity, 'check_id': passed['id']})[0] == 409

            assert api(review_path + '/rerun', 'POST', identity, timeout=55)[0] == 204
            rerun = api(review_path)[1]['check']
            assert rerun['status'] == 'passed' and rerun['id'] != passed['id']
            assert api(review_path + '/approve', 'POST', {**identity, 'check_id': passed['id']})[0] == 409

            saved_patch = evidence / 'change.diff'
            saved_patch.write_text(patch + 'tampered\n')
            assert not api(review_path)[1]['patch_available']
            assert api(review_path + '/approve', 'POST', {**identity, 'check_id': rerun['id']})[0] == 409
            assert api(review_path + '/rerun', 'POST', identity)[0] == 409
            assert api(f"/tasks/{executed['id']}/evidence/change.diff")[0] == 409
            saved_patch.write_text(patch)

            approval = {**identity, 'check_id': rerun['id']}
            assert api(review_path + '/approve', 'POST', approval)[0] == 204
            approved = api(review_path)[1]
            assert approved['approval']['check_id'] == rerun['id']
            assert api(review_path + '/approve', 'POST', approval)[0] == 204
            assert api(review_path + '/rerun', 'POST', identity)[0] == 409
            server.terminate()
            server.wait(timeout=5)
            server = start()
            assert api(review_path) == (200, approved)
            status, recent = api('/tasks')
            assert status == 200
            assert next(goal for goal in recent if goal['id'] == executed['id'])['patch_approved']
            assert run('git', '-C', fixture, 'rev-parse', 'HEAD') == current_head
            assert run('git', '-C', fixture, 'status', '--porcelain') == original_status
            assert greeting.read_text() == 'unsaved source change\n'
            assert not (fixture / 'untracked.txt').exists()
            assert not list(artifacts.glob('review-*'))
            assert set(containers()) <= before_review
            print('Review smoke passed: saved decision, isolated original-base rerun, stale and failed checks, patch integrity, and approval persistence')
            print(f'{runtime} smoke passed: pre-claim rejection, real Codex sign-in block, '
                  'synthetic turn, container cleanup, and evidence retrieval')

        slack_flags = ['-app-id', 'A11', '-workspace-id', 'T11', '-operator-id', 'U11', '-dm-id', 'D11']
        event = {'event_id': 'Ev11', 'app_id': 'A11', 'workspace_id': 'T11', 'operator_id': 'U11',
                 'channel_id': 'D11', 'type': 'message', 'channel_type': 'im', 'bot': False,
                 'text': 'goal Review the synthetic Slack snapshot'}

        def slack_import_raw(incoming, flags=slack_flags):
            return subprocess.run([binary, 'slack-import', *flags], input=incoming, text=True,
                                  capture_output=True, timeout=15)

        def slack_import(incoming, flags=slack_flags):
            return slack_import_raw(json.dumps(incoming), flags)

        event_json = json.dumps(event)
        for malformed in ('{', event_json + '\n' + event_json, event_json + '\nnot-json',
                          event_json.ljust(64 * 1024 + 1)):
            rejected = slack_import_raw(malformed)
            assert rejected.returncode != 0, rejected.stdout
            assert 'expected one bounded normalized Slack event' in rejected.stderr, rejected.stderr

        for changes in ({'app_id': 'A99'}, {'workspace_id': 'T99'}, {'operator_id': 'U99'},
                        {'channel_id': 'D99'}, {'channel_type': 'mpim'}, {'channel_type': 'channel'},
                        {'bot': True}, {'subtype': 'message_changed'}, {'type': 'approval'},
                        {'text': 'approve 17'}, {'text': 'goal ' + 'x' * 4097}):
            rejected = slack_import(event | changes)
            assert rejected.returncode != 0, changes
        assert slack_import({key: value for key, value in event.items() if key != 'bot'}).returncode != 0
        assert api('/project-decision', 'POST', {'body': 'Use the local Slack intake fixture decision.'})[0] == 201
        with ThreadPoolExecutor(max_workers=2) as pool:
            imported = list(pool.map(slack_import, [event, event]))
        assert all(result.returncode == 0 for result in imported), [result.stderr for result in imported]
        assert sorted(result.stdout.strip() for result in imported) == [
            'Imported one Slack goal', 'Slack event already imported',
        ]
        server.terminate()
        server.wait(timeout=5)
        server = start()
        replay = slack_import(event)
        assert replay.returncode == 0 and replay.stdout.strip() == 'Slack event already imported'
        assert slack_import(event | {'text': 'goal Different goal with same event ID'}).returncode != 0
        other_workspace = slack_flags.copy()
        other_workspace[3] = 'T99'
        assert slack_import(event | {'workspace_id': 'T99', 'event_id': 'EV99'}, other_workspace).returncode != 0

        status, recent = api('/tasks')
        assert status == 200
        slack_tasks = [task for task in recent if 'Slack snapshot' in task['goal']]
        assert len(slack_tasks) == 1
        slack_task, = slack_tasks
        assert slack_task['goal'] == 'Review the synthetic Slack snapshot' and slack_task['status'] == 'queued'
        assert slack_task['decision']['body'] == 'Use the local Slack intake fixture decision.'
        status, claimed = api('/tasks/claim', 'POST', {})
        assert status == 200 and claimed['id'] == slack_task['id']
        print('Slack intake smoke passed: scope, task visibility, concurrent deduplication, and replay after restart')

        payload = {'goal': 'Read the diagnostic attachment', 'attachments': [
            {'name': 'diagnostic.log', 'data': b64encode(b'Synthetic diagnostic').decode()},
        ]}
        assert api('/tasks', 'POST', payload | {'attachments': [
            {'name': '../forbidden.txt', 'data': payload['attachments'][0]['data']},
        ]})[0] == 400
        status, message = api('/tasks', 'POST', payload)
        assert status == 201
        assert message['attachments'] == [{'name': 'diagnostic.log', 'mime': 'text/plain'}]
        route = f"/tasks/{message['id']}"
        server.terminate()
        server.wait(timeout=5)
        server = start()
        assert api(route) == (200, message)
        assert api('/tasks/claim', 'POST', {'task_id': message['id']})[0] == 204
        status, lease = api('/tasks/claim', 'POST', {'task_id': message['id'], 'accept_attachments': True})
        assert status == 200 and lease['id'] == message['id']
        assert lease['attachments'] == [message['attachments'][0] | {'data': payload['attachments'][0]['data']}]
        assert api(route)[1]['attachments'] == message['attachments']
        print('Attachment smoke passed: validation, metadata-only history, restart persistence, and Codex-only claim')
    finally:
        server.terminate()
        server.wait(timeout=5)
