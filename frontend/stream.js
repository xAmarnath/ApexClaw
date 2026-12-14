// Network reads can end anywhere, including inside UTF-8 or a JSON string.
async function* readChatEvents(body) {
    const reader = body.getReader();
    const decoder = new TextDecoder('utf-8');
    let pending = '';
    let eventLines = [];
    let completed = false;
    try {
        while (true) {
            const { value, done } = await reader.read();
            pending += done ? decoder.decode() : decoder.decode(value, { stream: true });
            let end;
            while ((end = pending.indexOf('\n')) !== -1) {
                const line = pending.slice(0, end).replace(/\r$/, '');
                pending = pending.slice(end + 1);
                if (line === '') {
                    if (!eventLines.length) continue;
                    const payload = eventLines.join('\n');
                    eventLines = [];
                    if (payload === '[DONE]') { completed = true; continue; }
                    const event = JSON.parse(payload);
                    if (event.type === 'done' || event.type === 'error') completed = true;
                    yield event;
                } else if (line.startsWith('data:')) {
                    eventLines.push(line.slice(5).replace(/^ /, ''));
                }
            }
            if (done) {
                if (pending.trim() || eventLines.length || !completed) {
                    throw new Error('The response stream ended before completion.');
                }
                return;
            }
        }
    } finally {
        reader.releaseLock();
    }
}
if (typeof module !== 'undefined') module.exports = { readChatEvents };
