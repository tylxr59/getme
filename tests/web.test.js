const test = require('node:test');
const assert = require('node:assert/strict');
const Client = require('../web/static/api-client');
const ListState = require('../web/static/list-state');

test('ambiguous network failure retries identical envelope', async () => {
    const bodies = [];
    global.fetch = async (url, options) => {
        bodies.push(options.body);
        if (bodies.length === 1) throw new Error('Disconnected after save');
        return { ok: true, json: async () => ({ revision: 2,
            results: [{ id: 'stable', item_id: 7 }], items: [{ id: 7, name: 'Milk' }] }) };
    };
    const client = new Client('', { revision: 1, items: [] });
    const result = await client.action('add', { name: 'Milk', request_id: 'stable' });
    assert.equal(bodies[0], bodies[1]);
    assert.equal(result.item.id, 7);
});

test('conflict refreshes baseline without replaying rejected change', async () => {
    const bodies = [];
    global.fetch = async (url, options) => {
        bodies.push(`${options.method} ${url}`);
        if (options.method === 'POST') return { ok: false, status: 409, json: async () => ({ error: { code: 'conflict', message: 'Changed' } }) };
        return { ok: true, json: async () => ({ revision: 4, items: [] }) };
    };
    const client = new Client('', { revision: 1, items: [] });
    await assert.rejects(client.action('delete', { id: 7 }), /Changed/);
    assert.deepEqual(bodies, ['POST api/list/operations', 'GET api/list']);
    assert.equal(client.snapshot.revision, 4);
});

test('clear captures specific checked items from confirmed snapshot', async () => {
    let sent;
    global.fetch = async (url, options) => {
        sent = JSON.parse(options.body);
        return { ok: true, json: async () => ({ revision: 2, results: [], items: [] }) };
    };
    const client = new Client('', { revision: 1, items: [{ id: 1, checked: true }, { id: 2, checked: false }] });
    await client.action('clear_checked');
    assert.deepEqual(sent.operations[0].item_ids, [1]);
    assert.equal(sent.revision, 1);
});

test('unauthorized is definitive and not retried', async () => {
    let calls = 0;
    global.fetch = async () => { calls++; return { ok: false, status: 401, json: async () => ({ error: { code: 'unauthorized', message: 'Sign in' } }) }; };
    const client = new Client('', { revision: 1, items: [] });
    await assert.rejects(client.action('fetch'), error => error.code === 'unauthorized');
    assert.equal(calls, 1);
});

test('writes remain ordered after a failure and refresh guard stays active', async () => {
    let release;
    const gate = new Promise(resolve => { release = resolve; });
    const seen = [];
    const state = new ListState(() => seen.push('settled'));
    const one = state.enqueue(async () => { await gate; seen.push('first'); throw new Error('No'); });
    const two = state.enqueue(async () => { seen.push('second'); });
    assert.equal(state.pendingWrites, 2);
    release();
    await assert.rejects(one);
    await two;
    assert.equal(state.pendingWrites, 0);
    assert.ok(seen.indexOf('second') > seen.indexOf('first'));
});
