// Starts the real mailbox handler over a fake mail source (see
// mail_qa_fixture_test.go) for the browser tests and resolves its base URL.
'use strict';
const { spawn, execFileSync } = require('node:child_process');
const os = require('node:os');
const path = require('node:path');
const fs = require('node:fs');

function startFixture(kind) {
    return new Promise((resolve, reject) => {
        // `go test` does not hand its stdin to the test, so run the compiled test binary.
        let bin;
        try {
            const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mailqa-'));
            bin = path.join(dir, 'web.test');
            execFileSync('go', ['test', '-c', '-o', bin], { cwd: __dirname, stdio: 'pipe' });
        } catch (e) { reject(e); return; }
        const child = spawn(bin, ['-test.run', '^TestMailQAFixtureServer$', '-test.v'], {
            cwd: __dirname, env: { ...process.env, CLOCHE_MAIL_QA_FIXTURE: kind }, stdio: ['pipe', 'pipe', 'pipe'],
        });
        let out = '';
        const timer = setTimeout(() => { child.kill(); reject(new Error('fixture did not start: ' + out)); }, 180000);
        child.stdout.on('data', (d) => {
            out += d;
            const m = /FIXTURE_URL (\S+)/.exec(out);
            if (m) {
                clearTimeout(timer);
                resolve({ url: m[1], stop: () => { child.stdin.end(); setTimeout(() => child.kill(), 2000).unref(); } });
            }
        });
        child.stderr.on('data', (d) => { out += d; });
        child.on('error', (e) => { clearTimeout(timer); reject(e); });
        child.on('exit', () => { clearTimeout(timer); reject(new Error('fixture exited: ' + out)); });
    });
}

module.exports = { startFixture };
