import assert from 'node:assert/strict';
import {execFile, spawn} from 'node:child_process';
import {randomBytes} from 'node:crypto';
import {once} from 'node:events';
import {writeFile} from 'node:fs/promises';
import {createServer} from 'node:net';
import {join} from 'node:path';
import {setTimeout} from 'node:timers/promises';
import {promisify} from 'node:util';

const run = promisify(execFile);

async function loopbackAddress() {
  const listener = createServer();
  listener.listen(0, '127.0.0.1');
  await once(listener, 'listening');
  const {address, port} = listener.address();
  await new Promise(resolve => listener.close(resolve));
  return `${address}:${port}`;
}

export async function startMotionOperator(directory) {
  assert.ok(process.env.EXT_PLUGIN_LIBRARY, 'set EXT_PLUGIN_LIBRARY to the native Ext host library');
  const executable = join(directory, process.platform === 'win32' ? 'cymy.exe' : 'cymy');
  const inventory = join(directory, 'devices.json');
  const token = randomBytes(32).toString('hex');
  const env = {
    ...process.env,
    CYMONKEY_PLUGIN_DIR: join(directory, 'plugins'),
    CYMONKEY_DEVICE_CONFIG: inventory,
    CYMONKEY_OPERATOR_TOKEN: token,
  };
  await Promise.all([
    run('go', ['build', '-o', executable, './src']),
    writeFile(inventory, JSON.stringify({devices: [{id: 'motion', hapticSimulator: {maxIntensity: 0.5}}]})),
  ]);
  await run('bash', ['scripts/install-packages.sh', '--cymy', executable, 'device'], {env});

  const address = await loopbackAddress();
  const url = `http://${address}`;
  const operator = spawn(executable, ['operator', 'serve', '--bind', address,
    '--userscripts-store', join(directory, 'userscripts')], {env, stdio: ['ignore', 'ignore', 'pipe']});
  const exited = new Promise(resolve => operator.once('close', resolve));
  let spawnError;
  let diagnostics = '';
  operator.once('error', error => { spawnError = error; });
  operator.stderr.setEncoding('utf8').on('data', chunk => { diagnostics += chunk; });
  const close = async () => {
    operator.kill();
    await exited;
  };

  try {
    const deadline = Date.now() + 5000;
    while (true) {
      if (spawnError) throw spawnError;
      assert.equal(operator.exitCode, null, diagnostics);
      const health = await fetch(`${url}/healthz`, {signal: AbortSignal.timeout(500)}).catch(() => null);
      if (health?.ok) break;
      if (Date.now() >= deadline) throw new Error(`Board operator did not become ready: ${diagnostics}`);
      await setTimeout(50);
    }
  } catch (error) {
    await close();
    throw error;
  }

  return {
    async request(method, pathname, json, {expected = 200, authenticate = true} = {}) {
      const response = await fetch(url + pathname, {
        method,
        headers: {
          ...(authenticate && {Authorization: `Bearer ${token}`}),
          ...(json !== undefined && {'Content-Type': 'application/json'}),
        },
        body: JSON.stringify(json),
        redirect: 'error',
        signal: AbortSignal.timeout(5000),
      });
      const body = await response.text();
      assert.equal(response.status, expected, `${method} ${pathname}: ${body}`);
      return body ? JSON.parse(body) : undefined;
    },
    close,
  };
}
