let currentMnemonic = '';
let currentLocale = 'en_US';
let onTtlUpdate = null;
let onUnauthorized = null;

export function configureSelfApi({ mnemonic, locale, onTtl, onUnauth }) {
  if (mnemonic !== undefined) currentMnemonic = mnemonic || '';
  if (locale) currentLocale = locale;
  if (onTtl) onTtlUpdate = onTtl;
  if (onUnauth) onUnauthorized = onUnauth;
}

export function getSelfAttachmentUrl(attId, download = false) {
  return `/api/${encodeURIComponent(currentMnemonic)}/sc/att/${encodeURIComponent(attId)}/content${download ? '?download=true' : ''}`;
}

function isPublicAuthPath(path) {
  return (
    path.startsWith('/info') ||
    path.startsWith('/login') ||
    path.startsWith('/register') ||
    path.startsWith('/change-password') ||
    path.startsWith('/logout')
  );
}

async function parseErrorResponse(res) {
  let payload = null;
  try {
    const text = await res.text();
    payload = text ? JSON.parse(text) : null;
  } catch {
    payload = null;
  }
  const msg = payload?.error || payload?.message || `${res.status} ${res.statusText}`;
  const err = new Error(msg);
  err.status = res.status;
  err.payload = payload;
  return err;
}

export async function selfRequest(path, options = {}) {
  if (!currentMnemonic) {
    throw new Error('Missing tenant mnemonic');
  }
  const cleanPath = path.startsWith('/') ? path : `/${path}`;
  const url = `/api/${encodeURIComponent(currentMnemonic)}/sc${cleanPath}`;

  const headers = {
    'X-Locale': currentLocale,
    ...(options.headers || {})
  };
  if (options.body && !(options.body instanceof FormData) && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }

  const res = await fetch(url, {
    ...options,
    headers,
    credentials: 'include'
  });

  const ttlHeader = res.headers.get('X-Session-TTL');
  if (ttlHeader !== null && onTtlUpdate) {
    const parsed = parseInt(ttlHeader, 10);
    if (!isNaN(parsed)) onTtlUpdate(parsed);
  }

  if (res.status === 401 && !isPublicAuthPath(cleanPath) && onUnauthorized) {
    onUnauthorized();
  }

  if (!res.ok) {
    throw await parseErrorResponse(res);
  }

  if (res.status === 204) return null;
  return res.json();
}

export async function streamSelfChat({ query, conversationId, onEvent, signal }) {
  const url = `/api/${encodeURIComponent(currentMnemonic)}/sc/lr/chat`;
  const res = await fetch(url, {
    method: 'POST',
    credentials: 'include',
    signal,
    headers: {
      'Content-Type': 'application/json',
      'Accept': 'application/x-ndjson',
      'X-Locale': currentLocale
    },
    body: JSON.stringify({
      prompt: query,
      conversation_id: conversationId || ''
    })
  });

  const ttlHeader = res.headers.get('X-Session-TTL');
  if (ttlHeader !== null && onTtlUpdate) {
    const parsed = parseInt(ttlHeader, 10);
    if (!isNaN(parsed)) onTtlUpdate(parsed);
  }

  if (res.status === 401 && onUnauthorized) {
    onUnauthorized();
  }

  if (!res.ok) {
    throw await parseErrorResponse(res);
  }

  const ct = String(res.headers.get('Content-Type') || '').toLowerCase();
  if (!res.body || !ct.includes('ndjson')) {
    const data = await res.json();
    if (onEvent) onEvent({ type: 'final', data });
    return data;
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let finalData = null;

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    let idx;
    while ((idx = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, idx).trim();
      buffer = buffer.slice(idx + 1);
      if (!line) continue;
      try {
        const evt = JSON.parse(line);
        if (onEvent) onEvent(evt);
        if (evt.type === 'final') {
          finalData = evt.data || evt;
        } else if (evt.type === 'error') {
          throw new Error(evt.message || evt.error || 'Chat request failed');
        }
      } catch (e) {
        if (e instanceof SyntaxError) continue;
        throw e;
      }
    }
  }
  const tail = buffer.trim();
  if (tail) {
    try {
      const evt = JSON.parse(tail);
      if (onEvent) onEvent(evt);
      if (evt.type === 'final') {
        finalData = evt.data || evt;
      } else if (evt.type === 'error') {
        throw new Error(evt.message || evt.error || 'Chat request failed');
      }
    } catch (e) {
      if (!(e instanceof SyntaxError)) throw e;
    }
  }
  return finalData;
}

export const selfApi = {
  getInfo: () => selfRequest('/info'),
  login: (loginId, password) =>
    selfRequest('/login', {
      method: 'POST',
      body: JSON.stringify({ mnemonic: currentMnemonic, loginId, password })
    }),
  register: (payload) =>
    selfRequest('/register', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  changePassword: (loginId, currentPassword, newPassword) =>
    selfRequest('/change-password', {
      method: 'POST',
      body: JSON.stringify({ mnemonic: currentMnemonic, loginId, currentPassword, newPassword })
    }),
  logout: () => selfRequest('/logout', { method: 'POST' }),
  getMe: () => selfRequest('/me'),
  savePreferences: (prefs) =>
    selfRequest('/preferences', {
      method: 'POST',
      body: JSON.stringify(prefs)
    }),
  getLookups: () => selfRequest('/lookups'),
  listRecords: (entity, params = {}) => {
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== null && String(v).trim() !== '') {
        qs.set(k, String(v));
      }
    });
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return selfRequest(`/records/${encodeURIComponent(entity)}${suffix}`);
  },
  getRecord: (entity, id) =>
    selfRequest(`/records/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`),
  listSR: (status = '') =>
    selfRequest(status ? `/sr?status=${encodeURIComponent(status)}` : '/sr'),
  getSR: (id) => selfRequest(`/sr/${encodeURIComponent(id)}`),
  createSR: (payload) =>
    selfRequest('/sr', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  addSRNote: (srId, noteText) =>
    selfRequest(`/sr/${encodeURIComponent(srId)}/notes`, {
      method: 'POST',
      body: JSON.stringify({ noteText })
    }),
  uploadSRAttachment: (srId, file) => {
    const fd = new FormData();
    fd.append('file', file);
    return selfRequest(`/sr/${encodeURIComponent(srId)}/attachments`, {
      method: 'POST',
      body: fd
    });
  },
  listConversations: () => selfRequest('/conversations?limit=40&depth=0'),
  getConversation: (id) => selfRequest(`/conversations/${encodeURIComponent(id)}?depth=2`),
  deleteConversation: (id) =>
    selfRequest(`/conversations/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  streamChat: streamSelfChat
};
