import test from 'node:test';
import assert from 'node:assert/strict';
import { createNuva } from '../dist/index.js';
import { acceptanceOf } from '../dist/internal.js';

const id1 = '01a175e0-31b3-da69-176e-0842e6f6602e';
const id2 = '01a175e0-31b3-da69-176e-0842e6f6602f';
const missingId = '01a175e0-31b3-da69-176e-0842e6f66030';

const downloadResponse = {
	items: [
		{
			asset_id: id1,
			download_url: 'https://files.invalid/a',
			expires_at: '2026-11-07T01:00:00Z',
			kind: 'video',
			mime: 'video/mp4',
			size_bytes: 2048,
			label: 'Hero Cut',
			filename: 'Hero Cut.mp4',
		},
		{
			asset_id: id2,
			download_url: 'https://files.invalid/b',
			expires_at: '2026-11-07T01:00:00Z',
			kind: 'image',
			mime: 'image/png',
			size_bytes: 512,
			label: null,
			filename: `${id2}.png`,
		},
	],
	missing_asset_ids: [missingId],
};

function client(respond) {
	const requests = [];
	const original = globalThis.fetch;
	globalThis.fetch = async (url, options) => {
		requests.push({
			url: String(url),
			method: options.method,
			body: typeof options.body === 'string' ? JSON.parse(options.body) : undefined,
			headers: options.headers,
		});
		return respond(requests.at(-1));
	};
	const nuva = createNuva({
		baseUrl: 'http://127.0.0.1:1/api',
		storeBaseUrl: 'https://store.invalid',
		getAccessToken: async () => 'fixture',
	});
	return {
		nuva,
		requests,
		restore: () => {
			nuva.close();
			globalThis.fetch = original;
		},
	};
}

test('assets.downloads posts asset_ids and returns presigned items and missing_asset_ids', async () => {
	const { nuva, requests, restore } = client(() => Response.json(downloadResponse));
	try {
		const result = await nuva.assets.downloads([id1, id2, missingId], { requestId: 'req-batch-1' });
		assert.equal(result.items.length, 2);
		assert.equal(result.items[0].asset_id, id1);
		assert.equal(result.items[0].filename, 'Hero Cut.mp4');
		assert.equal(result.items[1].label, null);
		assert.deepEqual(result.missing_asset_ids, [missingId]);
		assert.deepEqual(
			requests.map(({ url, method, body }) => ({ url, method, body })),
			[{ url: 'https://store.invalid/v1/assets/downloads', method: 'POST', body: { asset_ids: [id1, id2, missingId] } }],
		);
		assert.equal(new Headers(requests[0].headers).get('x-request-id'), 'req-batch-1');
	} finally {
		restore();
	}
});

test('assets.downloads validates bounds and UUIDs before sending', async () => {
	const { nuva, requests, restore } = client(() => Response.json(downloadResponse));
	try {
		const tooMany = Array.from({ length: 101 }, () => id1);
		for (const bad of [[], ['not-a-uuid'], tooMany]) {
			await assert.rejects(
				nuva.assets.downloads(bad),
				(error) => error.code === 'INVALID_INPUT' && acceptanceOf(error) === 'not_accepted',
			);
		}
		assert.equal(requests.length, 0);
	} finally {
		restore();
	}
});

test('assets.downloads rejects malformed backend responses', async () => {
	const { nuva, restore } = client(() => Response.json({ items: 'bad' }));
	try {
		await assert.rejects(nuva.assets.downloads([id1]), (error) => error.code === 'SERVICE_ERROR');
	} finally {
		restore();
	}
});
