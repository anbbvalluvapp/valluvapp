// Same-origin API client for the OLAP Analytical Agent (uses HttpOnly JWT cookies).
// Supports both central server-hosted reasoning (/agent/aa) and local Ollama reasoning
// paired with authoritative remote tool execution (/agent/aa/execute) and audit (/agent/audit).

import { checkLocalAIEngineHealth, defaultConversationTitle, generateConversationId } from '../../services/localAgent.js';

export function formatCleanError(raw) {
  if (!raw) return '';
  let msg = String(raw).trim();
  const pipeMatch = msg.match(/^\|?[^|[\]]+\[(.*)\]\|?$/s);
  if (pipeMatch && pipeMatch[1]) {
    msg = pipeMatch[1].trim();
  }
  return msg;
}

function buildBaseUrl(tenant, longRunning = false) {
  const cleanTenant = encodeURIComponent(tenant || '');
  const prefix = longRunning ? 'lr/s' : 's';
  return `/api/${cleanTenant}/${prefix}/agent`;
}

async function request(tenant, path, options = {}, longRunning = false) {
  const url = `${buildBaseUrl(tenant, longRunning)}/${path.replace(/^\/+/, '')}`;
  const res = await fetch(url, {
    credentials: 'include',
    headers: {
      'Accept': 'application/json',
      'Content-Type': 'application/json',
      ...(options.headers || {}),
    },
    ...options,
  });

  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const rawErr = data?.error || data?.message || `Request failed (${res.status})`;
    const err = new Error(formatCleanError(rawErr));
    err.status = res.status;
    throw err;
  }
  return data;
}

function buildLocalOLAPToolPrompt(tools, entitlements) {
  const today = new Date().toISOString().slice(0, 10);
  const compactEnt = { ...(entitlements || {}) };
  if (Array.isArray(compactEnt.role_grants)) {
    compactEnt.role_grants = compactEnt.role_grants.map(({ sub_scopes, ...rest }) => rest);
  }
  const toolLines = (tools || []).map((t) => {
    const hdr = [
      t.module ? `mod:${t.module}` : '',
      t.category ? `cat:${t.category}` : '',
      t.grain ? `grain:${t.grain}` : '',
      t.ui_representation ? `viz:${t.ui_representation}` : '',
    ].filter(Boolean).join(' ');
    const params = Array.isArray(t.parameters) && t.parameters.length ? t.parameters.join(', ') : 'none';
    return `- ${t.name} [${hdr}]\n  desc: ${t.description}${t.sample_prompt ? `\n  sample: ${t.sample_prompt}` : ''}\n  params: ${params}`;
  });
  return [
    'You are Jeeboombaa Analytics, an enterprise OLAP Analytical Assistant.',
    `Current Date: ${today}`,
    `ENTITLEMENTS (authoritative): ${JSON.stringify(compactEnt)}`,
    'RULES:',
    '1. MULTI-ASK SELECTION (1 to max 3 tools): Select up to 3 complementary tools in tool_calls when multiple metrics are requested. Never exceed 3.',
    '2. PERIOD & GEO EXTRACTION: Only provide start_date/end_date in args OR period_expr when the user explicitly requests a time period; omit them for open-ended/all-time queries so server role tenure applies dynamically (one-sided start_date or end_date is supported). For geography, pass geo_expr or narrowed states/branches/facilities in args; server resolvers enforce scope deterministically.',
    '3. TENURE FITMENT: Enforce ENTITLEMENTS.role_grants across temporality ([since..till]) and scope. If outside entitled roles, dates, or scopes, return action "deny" explaining why.',
    '4. Reply with optional <thought>...</thought> followed by raw JSON (no markdown): {"action":"call_tools"|"respond"|"deny","tool_calls":[{"tool_name":"...","args":{...},"period_expr":"...","geo_expr":"...","role_hint":"..."}],"message":"..."}',
    '',
    'TOOLS:',
    ...toolLines,
  ].join('\n');
}

function parseLocalOLAPLLMDecision(raw) {
  let thinking = '';
  let cleaned = String(raw || '');
  const thoughtRegex = /<(?:thought|thinking)>([\s\S]*?)<\/(?:thought|thinking)>/gi;
  const thoughts = [];
  cleaned = cleaned.replace(thoughtRegex, (_, inner) => {
    if (inner && inner.trim()) thoughts.push(inner.trim());
    return '';
  });
  thinking = thoughts.join('\n');

  cleaned = cleaned.trim()
    .replace(/^```(?:json)?/i, '')
    .replace(/```$/i, '')
    .trim();

  // Scan balanced JSON objects and test from last to first
  const candidates = [];
  let inStr = false;
  let escaped = false;
  let depth = 0;
  let start = -1;
  for (let i = 0; i < cleaned.length; i++) {
    const ch = cleaned[i];
    if (escaped) { escaped = false; continue; }
    if (ch === '\\' && inStr) { escaped = true; continue; }
    if (ch === '"') { inStr = !inStr; continue; }
    if (inStr) continue;
    if (ch === '{') {
      if (depth === 0) start = i;
      depth++;
    } else if (ch === '}' && depth > 0) {
      depth--;
      if (depth === 0 && start >= 0) {
        candidates.push(cleaned.slice(start, i + 1));
        start = -1;
      }
    }
  }

  for (let i = candidates.length - 1; i >= 0; i--) {
    try {
      const parsed = JSON.parse(candidates[i]);
      if (parsed && typeof parsed.action === 'string' && parsed.action.trim()) {
        return { decision: parsed, thinking };
      }
    } catch (_) {}
  }

  try {
    const parsed = JSON.parse(cleaned);
    if (parsed && typeof parsed.action === 'string') {
      return { decision: parsed, thinking };
    }
  } catch (_) {}

  return {
    decision: { action: 'respond', message: cleaned },
    thinking,
  };
}

async function callLocalOllamaChat(aiUrl, model, messages) {
  const resp = await fetch(`${aiUrl.replace(/\/+$/, '')}/api/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      model,
      messages,
      stream: false,
      options: { temperature: 0.1, top_p: 0.9 },
    }),
  });
  if (!resp.ok) {
    throw new Error(`Local Ollama returned status ${resp.status}`);
  }
  const data = await resp.json();
  const content = data?.message?.content || '';
  const thinking = data?.message?.thinking || '';
  const tokens = (data?.prompt_eval_count || 0) + (data?.eval_count || 0);
  return { content, thinking, tokens };
}

async function runLocalOlapPrompt(tenant, { conversationId, title, prompt, history = [], onProgress }, health) {
  const startedAt = performance.now();
  const steps = [];
  const emitStep = (bullet) => {
    steps.push(bullet);
    onProgress?.({ type: 'step', bullet, duration_ms: 0, total_tokens: 0 });
  };

  emitStep('Resolving entitlements and analytical catalog');
  const catalogRes = await olapApi.listTools(tenant);
  const entitlements = catalogRes?.entitlements || {};
  const tools = Array.isArray(catalogRes?.tools) ? catalogRes.tools : [];
  const cid = conversationId || generateConversationId('olap', tenant, entitlements?.user_id);
  const effectiveTitle = title || defaultConversationTitle(prompt);

  emitStep('Selecting analytical metric and parameters (step 1)');
  const sysPrompt = buildLocalOLAPToolPrompt(tools, entitlements);
  const historyMsgs = (Array.isArray(history) ? history.slice(-8) : [])
    .filter((h) => h && h.role && h.content)
    .map((h) => {
      let content = h.content;
      const hArts = Array.isArray(h.artifacts) && h.artifacts.length ? h.artifacts : (h.artifact ? [h.artifact] : []);
      if (h.role === 'assistant' && hArts.length) {
        const digests = hArts.map((a) => `[Digest: tool=${a.tool_name} params=${JSON.stringify(a.applied_params || {})} rows=${a.row_count}]`);
        content = `${content}\n${digests.join('\n')}`;
      }
      return { role: h.role, content };
    });

  const planRes = await callLocalOllamaChat(health.url, health.model, [
    { role: 'system', content: sysPrompt },
    ...historyMsgs,
    { role: 'user', content: prompt },
  ]);

  let totalTokens = planRes.tokens || 0;
  const { decision, thinking: parsedThought } = parseLocalOLAPLLMDecision(planRes.content);
  const combinedThought = [planRes.thinking, parsedThought].filter(Boolean).join('\n');
  const action = String(decision?.action || '').trim().toLowerCase();

  const turn = {
    id: `a-${Date.now()}`,
    role: 'assistant',
    content: '',
    thinking: combinedThought || undefined,
    steps,
    duration_ms: 0,
    total_tokens: totalTokens,
    artifact: null,
    artifacts: [],
    denied: false,
    created_at: new Date().toISOString(),
  };

  const toolExecutions = [];

  if (action === 'deny') {
    turn.denied = true;
    turn.content = decision.message || 'Your current role or data entitlements do not permit this analytical query.';
  } else if (action === 'call_tool' || action === 'call_tools') {
    const rawCalls = Array.isArray(decision.tool_calls) && decision.tool_calls.length > 0
      ? decision.tool_calls
      : (decision.tool_name ? [{ tool_name: decision.tool_name, args: decision.args || {} }] : []);
    const calls = rawCalls.slice(0, 3);

    const validCalls = [];
    const denialNotes = [];
    for (const c of calls) {
      const tName = String(c?.tool_name || '').trim();
      const matched = tools.find((t) => t.name === tName);
      if (!matched) {
        denialNotes.push(`Access denied or unknown metric: "${tName}".`);
      } else {
        validCalls.push({ call: c, tool: matched });
      }
    }

    if (validCalls.length === 0) {
      turn.denied = true;
      turn.content = denialNotes.join(' ') || 'No valid analytical tools were selected.';
    } else {
      validCalls.forEach(({ tool }, idx) => {
        emitStep(validCalls.length === 1
          ? `Querying OLAP store (${tool.name})`
          : `Querying OLAP (${idx + 1}/${validCalls.length}: ${tool.name})`);
      });

      const settled = await Promise.allSettled(
        validCalls.map(({ call, tool }) =>
          olapApi.executeTool(tenant, tool.name, call.args || {}, {
            period_expr: call.period_expr,
            geo_expr: call.geo_expr,
            role_hint: call.role_hint,
          })
        )
      );

      const artifacts = [];
      settled.forEach((res, idx) => {
        const tName = validCalls[idx].tool.name;
        if (res.status === 'fulfilled') {
          if (res.value?.tool_execution_detail) {
            toolExecutions.push(res.value.tool_execution_detail);
          }
          if (res.value?.artifact) {
            artifacts.push(res.value.artifact);
          }
        } else {
          denialNotes.push(`${tName}: ${formatCleanError(res.reason?.message || 'Execution failed.')}`);
        }
      });

      if (artifacts.length === 0) {
        turn.denied = settled.every((r) => r.status === 'rejected' && r.reason?.status === 403);
        turn.content = denialNotes.join(' ') || 'Analytical tool execution failed.';
      } else {
        turn.artifacts = artifacts;
        turn.artifact = artifacts[0];
        const allEmpty = artifacts.every((a) => !a || a.row_count === 0);
        if (allEmpty) {
          turn.content = `No matching records were found across ${artifacts.length} queried metric(s) with the selected filters.${denialNotes.length ? ' ' + denialNotes.join(' ') : ''}`;
        } else {
          emitStep('Synthesizing analytical summary');
          const previews = artifacts.map((a) => ({
            tool: a.tool_name,
            params: a.applied_params,
            rows: a.row_count,
            sample: (a.rows || []).slice(0, 10),
          }));
          try {
            const synthRes = await callLocalOllamaChat(health.url, health.model, [
              {
                role: 'system',
                content: 'Summarize the OLAP result(s) in 2-4 concise, factual sentences, highlighting cross-metric insights when multiple results are present. No JSON or markdown tables; charts/grids render below.',
              },
              {
                role: 'user',
                content: `Q: ${prompt}\nData: ${JSON.stringify({ results: previews, notes: denialNotes })}`,
              },
            ]);
            totalTokens += synthRes.tokens || 0;
            turn.content = synthRes.content.trim() || `Executed ${artifacts.length} analytical metric(s).`;
          } catch (_) {
            turn.content = `Executed ${artifacts.length} analytical metric(s).`;
          }
        }
      }
    }
  } else {
    turn.content = decision.message || 'Could you clarify which analytical metric or time period you would like to inspect?';
  }

  turn.duration_ms = Math.round(performance.now() - startedAt);
  turn.total_tokens = totalTokens;

  // Persist turn + ToolExecutionDetail via central /agent/audit
  try {
    await request(tenant, 'audit', {
      method: 'POST',
      body: JSON.stringify({
        conversation_id: cid,
        title: effectiveTitle,
        prompt,
        response: turn.content,
        steps: {
          steps: turn.steps,
          thinking: turn.thinking || '',
          duration_ms: turn.duration_ms,
          total_tokens: turn.total_tokens,
          denied: turn.denied,
        },
        thinking: turn.thinking || '',
        raw_response: planRes.content || '',
        agent_kind: 'olap',
        tool_executions: toolExecutions,
      }),
    });
  } catch (_) {
    // Non-blocking audit persistence
  }

  return {
    conversation_id: cid,
    title: effectiveTitle,
    entitlements,
    turn,
    artifact: turn.artifact,
    artifacts: turn.artifacts,
  };
}

export const olapApi = {
  listTools: (tenant, module) =>
    request(tenant, module ? `aa/tools?module=${encodeURIComponent(module)}` : 'aa/tools', { method: 'GET' }),

  executeTool: (tenant, toolName, args, opts = {}) =>
    request(tenant, 'aa/execute', {
      method: 'POST',
      body: JSON.stringify({
        tool_name: toolName,
        args,
        ...(opts?.period_expr ? { period_expr: opts.period_expr } : {}),
        ...(opts?.geo_expr ? { geo_expr: opts.geo_expr } : {}),
        ...(opts?.role_hint ? { role_hint: opts.role_hint } : {}),
      }),
    }),

  listConversations: (tenant) => request(tenant, 'conversations?agent_kind=olap', { method: 'GET' }),

  getConversation: (tenant, conversationId) =>
    request(tenant, `conversations/${encodeURIComponent(conversationId)}`, { method: 'GET' }),

  renameConversation: (tenant, conversationId, title) =>
    request(tenant, 'title', {
      method: 'POST',
      body: JSON.stringify({ conversation_id: conversationId, title, agent_kind: 'olap' }),
    }),

  deleteConversation: (tenant, conversationId) =>
    request(tenant, `conversations/${encodeURIComponent(conversationId)}`, { method: 'DELETE' }),

  sendPrompt: async (tenant, { conversationId, title, prompt, history = [], onProgress }) => {
    const health = await checkLocalAIEngineHealth();
    const olapUrl = health?.olapUrl || health?.url;
    const olapModel = health?.olapModel || health?.model;
    if (health?.online && health.mode === 'local' && olapUrl && olapModel) {
      return runLocalOlapPrompt(tenant, { conversationId, title, prompt, history, onProgress }, {
        ...health,
        url: olapUrl,
        model: olapModel,
      });
    }

    const url = `${buildBaseUrl(tenant, true)}/aa`;
    const res = await fetch(url, {
      method: 'POST',
      credentials: 'include',
      headers: {
        'Accept': 'application/x-ndjson, application/json',
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        conversation_id: conversationId || undefined,
        title: title || undefined,
        prompt,
      }),
    });

    if (!res.ok) {
      const data = await res.json().catch(() => ({}));
      const rawErr = data?.error || data?.message || `Request failed (${res.status})`;
      const err = new Error(formatCleanError(rawErr));
      err.status = res.status;
      throw err;
    }

    const contentType = res.headers.get('Content-Type') || '';
    if (contentType.includes('application/x-ndjson') && res.body) {
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';
      let finalData = null;

      const processLine = (line) => {
        const trimmed = line.trim();
        if (!trimmed) return;
        const evt = JSON.parse(trimmed);
        if (evt.type === 'step' && evt.bullet) {
          onProgress?.({
            type: 'step',
            bullet: evt.bullet,
            duration_ms: evt.duration_ms || 0,
            total_tokens: evt.total_tokens || 0,
          });
        } else if (evt.type === 'error') {
          throw new Error(formatCleanError(evt.error || 'Request failed'));
        } else if (evt.type === 'final') {
          finalData = evt;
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
      if (!finalData) {
        throw new Error('Analytics stream ended without a final response.');
      }
      return finalData;
    }

    return res.json();
  },
};
