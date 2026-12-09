/**
 * Local & Remote AI Agent Service
 * Coordinates conversation IDs, tool discovery/caching, execution, and audit persistence.
 */

const LOCAL_HOST_URL = 'http://127.0.0.1:11180';

export const CRUD_ACTIONS = Object.freeze({
    GET: 'get',
    CREATE: 'create',
    UPDATE: 'update',
    DELETE: 'delete',
    SEARCH: 'search'
});

export const HTTP_METHODS = Object.freeze({
    GET: 'GET',
    POST: 'POST',
    DELETE: 'DELETE'
});

/**
 * Generates a unique conversation ID using <prefix>_<base64url(tenant_id:user_id:timestamp)>.
 * Prefix is 'data' for DataAgent or 'olap' for AnalyticAgent.
 */
export function generateConversationId(kind = 'data', tenantId = '', userId = 'user', timestamp = Date.now()) {
    const prefix = kind === 'olap' ? 'olap' : 'data';
    const raw = `${String(tenantId || '').trim()}:${String(userId || 'user').trim()}:${timestamp}`;
    let b64 = '';
    try {
        const bytes = new TextEncoder().encode(raw);
        let bin = '';
        for (let i = 0; i < bytes.length; i++) {
            bin += String.fromCharCode(bytes[i]);
        }
        b64 = btoa(bin);
    } catch (_) {
        b64 = btoa(raw);
    }
    const base64Url = b64.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    return `${prefix}_${base64Url}`;
}

/**
 * Builds the default conversation title: first 64 characters followed by "...".
 */
export function defaultConversationTitle(prompt = '') {
    const clean = String(prompt || '').trim().replace(/\s+/g, ' ');
    if (!clean) return 'New Conversation...';
    const chars = Array.from(clean);
    const slice = chars.length > 64 ? chars.slice(0, 64).join('') : clean;
    return `${slice}...`;
}

/**
 * Clears an in-flight conversation state from central server memory.
 */
export async function clearServerSession(mnemonic, conversationId) {
    if (!mnemonic || !conversationId) return;
    try {
        await fetch(`/api/${mnemonic}/s/agent/session`, {
            method: 'DELETE',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify({ conversation_id: conversationId })
        });
    } catch (_) {
        // Non-blocking cleanup
    }
}

let inMemoryTools = [];
let inMemoryEtag = '';
let inMemoryTimestamp = '';

export function getCachedTools() {
    if (inMemoryTools && inMemoryTools.length > 0) {
        return {
            tools: inMemoryTools,
            etag: inMemoryEtag,
            timestamp: inMemoryTimestamp,
            fromCache: true
        };
    }
    return { tools: [], etag: '', timestamp: '', fromCache: false };
}

/**
 * Fetches DataAgent tool definitions from /api/:mnemonic/s/agent/da/tools with ETag caching.
 */
export async function syncToolsWithServer(mnemonic, module) {
    if (!mnemonic) {
        return { tools: [], etag: '', status: 'no_mnemonic', updatedAt: '' };
    }
    const cached = getCachedTools();
    const headers = { 'Accept': 'application/json' };
    if (cached.etag) {
        headers['If-None-Match'] = cached.etag;
    }

    try {
        const url = module
            ? `/api/${mnemonic}/s/agent/da/tools?module=${encodeURIComponent(module)}`
            : `/api/${mnemonic}/s/agent/da/tools`;
        const resp = await fetch(url, {
            method: 'GET',
            headers,
            credentials: 'include'
        });

        if (resp.status === 304 && cached.tools.length > 0) {
            return {
                tools: cached.tools,
                etag: cached.etag,
                status: 'cached_validated',
                updatedAt: cached.timestamp
            };
        }

        if (resp.ok) {
            const payload = await resp.json();
            const freshTools = Array.isArray(payload) ? payload : (payload?.tools || []);
            const newEtag = resp.headers.get('ETag') || `W/"${Date.now()}"`;
            const now = new Date().toLocaleTimeString();

            inMemoryTools = freshTools;
            inMemoryEtag = newEtag;
            inMemoryTimestamp = now;

            return {
                tools: freshTools,
                agentName: payload?.agent_name || 'Jeeboombaa Query',
                etag: newEtag,
                status: 'fresh_fetched',
                updatedAt: now
            };
        }
    } catch (err) {
        console.warn('Network sync failed, falling back to local cache:', err);
    }

    return {
        tools: cached.tools,
        etag: cached.etag,
        status: cached.tools.length > 0 ? 'offline_cached' : 'empty',
        updatedAt: cached.timestamp
    };
}

let cachedAIEngineHealth = null;

export async function checkLocalAIEngineHealth() {
    if (cachedAIEngineHealth) {
        return cachedAIEngineHealth;
    }
    try {
        const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
        const timer = controller ? setTimeout(() => controller.abort(), 1500) : null;
        const resp = await fetch('/local-ai/status', {
            method: 'GET',
            headers: { 'Accept': 'application/json' },
            signal: controller ? controller.signal : undefined
        });
        if (timer) clearTimeout(timer);
        if (resp.ok) {
            const ct = resp.headers.get('Content-Type') || '';
            if (ct.includes('application/json')) {
                const data = await resp.json();
                if (data && data.mode === 'local') {
                    const resolvedDataModel = data.data_model || data.model || '';
                    const resolvedOlapModel = data.olap_model || data.model || '';
                    cachedAIEngineHealth = {
                        online: true,
                        mode: 'local',
                        model: resolvedDataModel,
                        dataModel: resolvedDataModel,
                        olapModel: resolvedOlapModel,
                        activeParams: 'Local Ollama',
                        device: 'Local Ollama',
                        url: data.data_url || data.url || LOCAL_HOST_URL,
                        dataUrl: data.data_url || data.url || LOCAL_HOST_URL,
                        olapUrl: data.olap_url || data.url || LOCAL_HOST_URL
                    };
                    return cachedAIEngineHealth;
                }
            }
        }
    } catch (_) {
        // Standalone browser or -remote mode
    }
    cachedAIEngineHealth = {
        online: true,
        mode: 'remote',
        model: 'Central Agent Engine (Server Hosted)',
        activeParams: 'Server Hosted',
        device: 'Central Server',
        url: ''
    };
    return cachedAIEngineHealth;
}

function formatLocalStepBullet(fnName = '', fnArgs = {}) {
    const tool = String(fnName).toLowerCase();
    const rawEntity = fnArgs.entity || fnArgs.search_spec?.root?.type || '';
    const entity = rawEntity
        ? String(rawEntity).replace(/(^|_)([a-z])/g, (_, __, c) => c.toUpperCase())
        : 'Record';
    let b = `Executing ${fnName || 'tool'}`;
    if (tool.includes('describe')) b = `Inspecting ${entity} schema`;
    else if (tool.includes('fetch_by_id') && fnArgs.id) b = `Fetching ${entity} #${fnArgs.id}`;
    else if (tool.includes('fetch_by_criteria')) b = fnArgs.criteria ? `Querying ${entity} (${fnArgs.criteria})` : `Querying ${entity}`;
    else if (tool.includes('search')) b = `Searching ${entity} library`;
    else if (tool.includes('create')) b = `Creating ${entity}`;
    else if (tool.includes('update')) b = `Updating ${entity} #${fnArgs.id || ''}`.trim();
    else if (tool.includes('delete')) b = `Deleting ${entity} #${fnArgs.id || ''}`.trim();
    b = b.trim();
    return b.length >= 50 ? `${b.slice(0, 47)}..` : b;
}

/**
 * Executes inference against central server DataAgent (/api/:mnemonic/lr/s/agent/da).
 */
export async function runRemoteAgentQuery({
    query,
    title,
    mnemonic,
    user,
    conversationId,
    currentModule,
    onProgress
}) {
    if (!mnemonic) {
        throw new Error('Tenant mnemonic is required. Access via /<mnemonic>/theapp/');
    }
    const startTime = performance.now();
    onProgress && onProgress({
        type: 'status',
        text: 'Thinking...'
    });

    const cid = conversationId || generateConversationId('data', mnemonic, user);
    const resp = await fetch(`/api/${mnemonic}/lr/s/agent/da`, {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
            'Accept': 'application/x-ndjson, application/json'
        },
        credentials: 'include',
        body: JSON.stringify({
            conversation_id: cid,
            title: title || undefined,
            prompt: query,
            module: currentModule || undefined
        })
    });

    if (!resp.ok) {
        let errMsg = 'The agent service encountered an issue processing this request.';
        try {
            const errData = await resp.json();
            if (errData && errData.error) {
                errMsg = typeof errData.error === 'string' ? errData.error : JSON.stringify(errData.error);
            }
        } catch (_) {
            try {
                const text = await resp.text();
                if (text && text.trim()) errMsg = text.trim();
            } catch (_) {}
        }
        if (typeof errMsg === 'string' && errMsg.startsWith('{') && errMsg.endsWith('}')) {
            try {
                const parsed = JSON.parse(errMsg);
                if (parsed.error) errMsg = parsed.error;
            } catch (_) {}
        }
        throw new Error(errMsg);
    }

    let data = null;
    const contentType = resp.headers.get('Content-Type') || '';
    if (contentType.includes('application/x-ndjson') && resp.body) {
        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';
        const processLine = (line) => {
            const trimmed = line.trim();
            if (!trimmed) return;
            const evt = JSON.parse(trimmed);
            if (evt.type === 'step' && evt.bullet) {
                onProgress && onProgress({
                    type: 'step',
                    bullet: evt.bullet,
                    duration_ms: evt.duration_ms || 0,
                    total_tokens: evt.total_tokens || 0
                });
            } else if (evt.type === 'error') {
                throw new Error(evt.error || 'The agent service encountered an issue processing this request.');
            } else if (evt.type === 'final') {
                data = evt;
            }
        };
        while (true) {
            const { value, done } = await reader.read();
            if (value) {
                buffer += decoder.decode(value, { stream: !done });
                const lines = buffer.split('\n');
                buffer = lines.pop() || '';
                for (const line of lines) {
                    processLine(line);
                }
            }
            if (done) break;
        }
        if (buffer.trim()) {
            processLine(buffer);
        }
        if (!data) {
            throw new Error('Agent stream ended without a final response.');
        }
    } else {
        data = await resp.json();
    }
    const durationMs = Math.round(performance.now() - startTime);

    return {
        conversationId: data.conversation_id || cid,
        title: data.title || title || defaultConversationTitle(query),
        reply: data.reply || 'No response from server agent.',
        steps: (data.metrics && data.metrics.tool_calls) || [],
        results: data.results || [],
        durationMs: (data.metrics && data.metrics.duration_ms) || durationMs,
        totalTokens: (data.metrics && data.metrics.total_tokens) || 0,
        activeParams: 'Server Hosted',
        model: (data.metrics && data.metrics.provider) ? `Central (${data.metrics.provider})` : 'Central Agent Engine',
        metrics: data.metrics || {}
    };
}

/**
 * Executes a client-side ReAct loop via vappu.exe local Ollama, or routes to central DataAgent.
 */
export async function runLocalAgentQuery(optionsOrQuery, ...rest) {
    let opts = {};
    if (optionsOrQuery && typeof optionsOrQuery === 'object') {
        opts = optionsOrQuery;
    } else {
        opts = {
            query: optionsOrQuery,
            currentModule: rest[0],
            mnemonic: rest[1] || rest[0],
            conversationId: rest[2],
            onProgress: rest[3]
        };
    }

    const {
        query,
        title,
        mnemonic,
        user,
        tools = inMemoryTools,
        currentModule,
        conversationId,
        onProgress
    } = opts;

    if (!mnemonic) {
        throw new Error('Tenant mnemonic is required. Access via /<mnemonic>/theapp/');
    }

    const cid = conversationId || generateConversationId('data', mnemonic, user);
    const health = await checkLocalAIEngineHealth();
    if (!health.online || health.mode === 'remote') {
        return runRemoteAgentQuery({
            query,
            title,
            mnemonic,
            user,
            conversationId: cid,
            currentModule,
            onProgress
        });
    }

    const startTime = performance.now();
    const steps = [];
    const results = [];
    const toolExecutions = [];

    const functionDefinitions = [];
    (tools || []).forEach(svc => {
        if (currentModule && svc.name !== currentModule) {
            return;
        }
        (svc.tools || []).forEach(t => {
            functionDefinitions.push({
                type: 'function',
                function: {
                    name: t.name,
                    description: t.description,
                    parameters: t.parameters || {}
                }
            });
        });
    });

    const localUrl = (health.dataUrl || health.url || LOCAL_HOST_URL).replace(/\/+$/, '');
    const localModel = health.dataModel || health.model || '';
    if (!localModel) {
        return runRemoteAgentQuery({
            query,
            title,
            mnemonic,
            user,
            conversationId: cid,
            currentModule,
            onProgress
        });
    }

    onProgress && onProgress({
        type: 'status',
        text: `Analyzing query with local ${localModel}...`
    });

    const messages = [
        {
            role: 'system',
            content: 'You are Jeeboombaa Query running locally on client hardware. Use available tools to fulfill user queries (call execute_<module>_describe_entity first when schema details are needed). Accept empty results as valid query responses and formulate a concise final answer.'
        },
        {
            role: 'user',
            content: query
        }
    ];

    let finalReply = 'No response from local engine.';
    let totalTokens = 0;
    const maxLocalLoops = 5;

    for (let loop = 0; loop < maxLocalLoops; loop++) {
        let localResp;
        try {
            const resp = await fetch(`${localUrl}/v1/chat/completions`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    model: localModel,
                    messages,
                    tools: functionDefinitions.length > 0 ? functionDefinitions : undefined,
                    temperature: 0.1
                })
            });
            if (!resp.ok) {
                throw new Error(`Local host returned ${resp.status}`);
            }
            localResp = await resp.json();
        } catch (err) {
            if (loop === 0) {
                console.warn('Local engine invocation failed, falling back directly to central agent:', err);
                return runRemoteAgentQuery({
                    query,
                    title,
                    mnemonic,
                    user,
                    conversationId: cid,
                    currentModule,
                    onProgress
                });
            }
            console.warn('Local synthesis/follow-up failed:', err);
            break;
        }

        totalTokens += localResp?.usage?.total_tokens || 0;
        const message = localResp?.choices?.[0]?.message;
        if (!message) {
            break;
        }
        messages.push(message);

        if (!message.tool_calls || message.tool_calls.length === 0) {
            if (message.content) {
                finalReply = message.content;
            }
            if (steps.length > 0) {
                onProgress && onProgress({ type: 'step', bullet: 'Responding' });
            }
            break;
        }

        for (const toolCall of message.tool_calls) {
            const fnName = toolCall.function.name;
            let fnArgs = {};
            try {
                fnArgs = typeof toolCall.function.arguments === 'string'
                    ? JSON.parse(toolCall.function.arguments)
                    : (toolCall.function.arguments || {});
            } catch (_) {
                fnArgs = { raw: toolCall.function.arguments };
            }

            onProgress && onProgress({
                type: 'tool_exec',
                tool: fnName,
                args: fnArgs
            });

            let toolObservation = null;
            try {
                const modMatch = fnName.match(/^execute_([^_]+)_/);
                const moduleName = currentModule || (modMatch ? modMatch[1] : '');
                const execResp = await fetch(`/api/${mnemonic}/s/agent/da/execute`, {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/json',
                        'Accept': 'application/json'
                    },
                    credentials: 'include',
                    body: JSON.stringify({
                        module: moduleName,
                        tool_name: fnName,
                        args: fnArgs
                    })
                });
                if (execResp.ok) {
                    const execData = await execResp.json();
                    if (execData.result) {
                        results.push(execData.result);
                        toolObservation = execData.result.data ?? execData.result;
                    } else {
                        toolObservation = execData;
                    }
                    if (execData.tool_execution_detail) {
                        toolExecutions.push(execData.tool_execution_detail);
                    }
                } else {
                    toolObservation = { error: `Server returned status ${execResp.status}` };
                }
            } catch (netErr) {
                toolObservation = { error: `Tool call failed: ${netErr.message}` };
            }

            steps.push({ tool: fnName, args: fnArgs, result: toolObservation });
            onProgress && onProgress({
                type: 'step',
                bullet: formatLocalStepBullet(fnName, fnArgs)
            });

            messages.push({
                role: 'tool',
                tool_call_id: toolCall.id,
                content: JSON.stringify(toolObservation)
            });
        }

        onProgress && onProgress({
            type: 'status',
            text: 'Synthesizing response from local engine...'
        });
    }

    const durationMs = Math.round(performance.now() - startTime);
    const effectiveTitle = title || defaultConversationTitle(query);
    try {
        fetch(`/api/${mnemonic}/s/agent/audit`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify({
                conversation_id: cid,
                title: effectiveTitle,
                prompt: query,
                response: finalReply,
                steps: {
                    bullets: steps.map(s => formatLocalStepBullet(s.tool, s.args)),
                    duration_ms: durationMs
                },
                agent_kind: 'oltp',
                tool_executions: toolExecutions
            })
        }).catch(e => console.warn('Audit record warning:', e));
    } catch (_) {}

    return {
        conversationId: cid,
        title: effectiveTitle,
        reply: finalReply,
        steps,
        results,
        durationMs,
        totalTokens,
        activeParams: 'Local Ollama',
        model: localModel
    };
}

/**
 * Fetches past DataAgent conversation sessions from central agent persistence.
 */
export async function fetchPastConversations(mnemonic, { fromDate, toDate, search, page = 1, pageSize = 20, sort = '-CreatedAt' } = {}) {
    if (!mnemonic) return { records: [], total_records: 0, page: 1, total_pages: 0, page_size: pageSize };
    try {
        let endpoint = `/api/${mnemonic}/s/agent/conversation`;
        const criteriaParts = ['AgentKind=oltp'];
        if (fromDate) {
            criteriaParts.push(`CreatedAt>=${encodeURIComponent(`${fromDate}T00:00:00Z`)}`);
        }
        if (toDate) {
            criteriaParts.push(`CreatedAt<=${encodeURIComponent(`${toDate}T23:59:59Z`)}`);
        }
        endpoint += `/${criteriaParts.join('&')}`;

        const qp = new URLSearchParams();
        if (page) qp.set('page', page);
        if (pageSize) qp.set('page_size', pageSize);
        if (sort) qp.set('sort', sort);
        endpoint += `?${qp.toString()}`;

        const resp = await fetch(endpoint, {
            method: 'GET',
            headers: { 'Accept': 'application/json' },
            credentials: 'include'
        });
        if (!resp.ok) return { records: [], total_records: 0, page: 1, total_pages: 0, page_size: pageSize };
        const data = await resp.json();

        const matchesSearch = (c) => {
            if (!search || !search.trim()) return true;
            const q = search.trim().toLowerCase();
            return (c.Title && c.Title.toLowerCase().includes(q)) ||
                (c.ConversationId && c.ConversationId.toLowerCase().includes(q));
        };

        if (data && data.records !== undefined) {
            if (Array.isArray(data.records)) {
                data.records = data.records.filter(matchesSearch);
            }
            return data;
        }

        let records = Array.isArray(data) ? data : (data ? [data] : []);
        records = records.filter(matchesSearch);
        records.sort((a, b) => new Date(b.CreatedAt || 0) - new Date(a.CreatedAt || 0));
        return {
            records,
            page: 1,
            page_size: records.length,
            total_records: records.length,
            total_pages: 1,
            start_record: records.length > 0 ? 1 : 0,
            end_record: records.length,
            has_next: false,
            has_prev: false,
            sort
        };
    } catch (err) {
        console.warn('Failed to fetch past conversations:', err);
        return { records: [], total_records: 0, page: 1, total_pages: 0, page_size: pageSize };
    }
}

/**
 * Fetches all PromptAndResponse exchanges (with hydrated ToolExecutions) for a conversation.
 */
export async function fetchConversationThread(mnemonic, conversationId) {
    if (!mnemonic || !conversationId) return [];
    try {
        const resp = await fetch(`/api/${mnemonic}/s/agent/conversations/${encodeURIComponent(conversationId)}`, {
            method: 'GET',
            headers: { 'Accept': 'application/json' },
            credentials: 'include'
        });
        if (!resp.ok) return [];
        const data = await resp.json();
        const rawList = Array.isArray(data?.contents) ? data.contents : [];
        const exchanges = rawList.filter(item => item && (item.Prompt !== undefined || item.Response !== undefined));
        exchanges.sort((a, b) => new Date(a.CreatedAt || 0) - new Date(b.CreatedAt || 0));
        return exchanges;
    } catch (err) {
        console.warn(`Failed to fetch thread for conversation ${conversationId}:`, err);
        return [];
    }
}

/**
 * Deletes/clears a conversation session.
 */
export async function deleteConversation(mnemonic, conversationId) {
    if (!mnemonic || !conversationId) return false;
    try {
        const resp = await fetch(`/api/${mnemonic}/s/agent/conversations/${encodeURIComponent(conversationId)}`, {
            method: 'DELETE',
            credentials: 'include'
        });
        return resp.ok;
    } catch (err) {
        console.warn(`Failed to delete conversation ${conversationId}:`, err);
        return false;
    }
}

/**
 * Updates a conversation's title via the unified /agent/title endpoint.
 */
export async function updateConversationTitle(mnemonic, conversationId, newTitle, agentKind = 'oltp') {
    if (!mnemonic || !conversationId || !newTitle) return false;
    try {
        const resp = await fetch(`/api/${mnemonic}/s/agent/title`, {
            method: 'POST',
            headers: {
                'Content-Type': 'application/json',
                'Accept': 'application/json'
            },
            credentials: 'include',
            body: JSON.stringify({
                conversation_id: conversationId,
                title: newTitle.trim(),
                agent_kind: agentKind
            })
        });
        return resp.ok;
    } catch (err) {
        console.warn('Failed to update conversation title in DB:', err);
        return false;
    }
}
