const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readChatEvents } = require('./stream.js');
const encode = text => new TextEncoder().encode(text);
function stream(parts) { return new ReadableStream({ start(controller) { for (const p of parts) controller.enqueue(p); controller.close(); } }); }
async function collect(body) { const events=[]; for await (const event of readChatEvents(body)) events.push(event); return events; }
test('SSE survives every split, including UTF-8 and JSON boundaries',async()=>{
 const expected=[{type:'tool_call',id:'1',name:'read_file'},{type:'chunk',chunk:'?? ?? **text**\nnext'},{type:'done',done:true}];
 const bytes=encode(expected.map(e=>'data: '+JSON.stringify(e)+'\r\n\r\n').join(''));
 for(let i=0;i<=bytes.length;i++) assert.deepEqual(await collect(stream([bytes.slice(0,i),bytes.slice(i)])),expected);
 assert.deepEqual(await collect(stream([...bytes].map(b=>new Uint8Array([b])))),expected);
});
test('truncated and malformed events report an error',async()=>{
 await assert.rejects(collect(stream([encode('data: {"type":"chunk"')])));
 await assert.rejects(collect(stream([encode('data: invalid\n\n')])));
 await assert.rejects(collect(stream([encode('data: {"type":"chunk","chunk":"partial"}\n\n')])));
});
