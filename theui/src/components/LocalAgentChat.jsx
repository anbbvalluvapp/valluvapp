import React, { useState, useEffect, useRef } from 'react';
import {
    getCachedTools,
    syncToolsWithServer,
    runLocalAgentQuery,
    clearServerSession,
    fetchPastConversations,
    fetchConversationThread,
    deleteConversation,
    updateConversationTitle,
    generateConversationId,
    defaultConversationTitle
} from '../services/localAgent.js';
import { getTenantMnemonic } from '../services/tenant.js';
import { useI18n } from '../services/i18n.jsx';
import { emitOpenEntityTab } from '../services/workspaceEvents.js';
import CameraScanModal from './CameraScanModal.jsx';
import { useMediaDevices } from '../hooks/useMediaDevices.js';
import { deriveRecordPresentation, isEntityDeletable, getCachedTableSchema } from '../services/entityMetadata.js';

export default function LocalAgentChat({
    session,
    activeModule,
    isOpen,
    setIsOpen,
    isMinimized,
    setIsMinimized,
    isFullscreen,
    setIsFullscreen
}) {
    const { t, formatDate, formatTime, locale } = useI18n();
    const [conversationId, setConversationId] = useState(
        () => session?.conversationId || generateConversationId('data', session?.tenantMnemonic || getTenantMnemonic(), session?.userId || session?.user)
    );
    const [selectedModule, setSelectedModule] = useState(activeModule || '');
    const [engineStatus, setEngineStatus] = useState({ online: true, model: 'Central Agent Engine', activeParams: 'Server Hosted', mode: 'remote' });
    const [toolCache, setToolCache] = useState({ count: 0, tools: [], etag: '', status: 'loading' });
    const [sessionTitle, setSessionTitle] = useState('New Conversation...');
    const [hasUserCustomTitle, setHasUserCustomTitle] = useState(false);
    const [isEditingTitle, setIsEditingTitle] = useState(false);
    const [titleInput, setTitleInput] = useState('');
    const [query, setQuery] = useState('');
    const [loading, setLoading] = useState(false);
    const [progressStatus, setProgressStatus] = useState('');
    const [historyOpen, setHistoryOpen] = useState(false);
    const [conversations, setConversations] = useState([]);
    const [historyPagination, setHistoryPagination] = useState({
        page: 1,
        pageSize: 20,
        totalRecords: 0,
        totalPages: 0,
        startRecord: 0,
        endRecord: 0,
        hasNext: false,
        hasPrev: false
    });
    const [historyLoading, setHistoryLoading] = useState(false);
    const [datePreset, setDatePreset] = useState('all');
    const [fromDate, setFromDate] = useState('');
    const [toDate, setToDate] = useState('');
    const [historySearch, setHistorySearch] = useState('');
    const [messages, setMessages] = useState(() => [
        {
            role: 'assistant',
            text: t('chat.welcome'),
            steps: [],
            meta: t('chat.ready')
        }
    ]);

    const [chatWidth, setChatWidth] = useState(() => {
        if (typeof window !== 'undefined') {
            try {
                const saved = localStorage.getItem('valluvapp_chat_width');
                const num = parseInt(saved, 10);
                if (!isNaN(num) && num >= 320 && num <= 1400) return num;
            } catch (_) {}
        }
        return 440;
    });
    const [isResizing, setIsResizing] = useState(false);

    const handleResizeMouseDown = (e) => {
        e.preventDefault();
        setIsResizing(true);
        const startX = e.clientX;
        const startWidth = chatWidth;
        document.body.classList.add('resizing-chat');

        const handleMouseMove = (moveEvent) => {
            const delta = startX - moveEvent.clientX;
            const maxWidth = Math.max(400, window.innerWidth - 320);
            const newWidth = Math.max(340, Math.min(maxWidth, startWidth + delta));
            setChatWidth(newWidth);
        };

        const handleMouseUp = (upEvent) => {
            setIsResizing(false);
            document.body.classList.remove('resizing-chat');
            window.removeEventListener('mousemove', handleMouseMove);
            window.removeEventListener('mouseup', handleMouseUp);
            const delta = startX - upEvent.clientX;
            const maxWidth = Math.max(400, window.innerWidth - 320);
            const finalWidth = Math.max(340, Math.min(maxWidth, startWidth + delta));
            try {
                localStorage.setItem('valluvapp_chat_width', String(finalWidth));
            } catch (_) {}
        };

        window.addEventListener('mousemove', handleMouseMove);
        window.addEventListener('mouseup', handleMouseUp);
    };

    const [cameraModalOpen, setCameraModalOpen] = useState(false);
    const [attachedImage, setAttachedImage] = useState(null);
    const { isListening, startVoiceInput, stopVoiceInput } = useMediaDevices();

    const handleVoiceToggle = () => {
        if (isListening) {
            stopVoiceInput();
        } else {
            startVoiceInput({
                locale: locale || 'en-US',
                onTranscript: (transcript) => {
                    setQuery(transcript);
                },
                onError: (errMessage) => {
                    setProgressStatus(errMessage);
                    setTimeout(() => setProgressStatus(''), 4000);
                }
            });
        }
    };

    const messagesEndRef = useRef(null);

    useEffect(() => {
        if (activeModule) {
            setSelectedModule(activeModule);
        }
    }, [activeModule]);

    useEffect(() => {
        if (session?.conversationId) {
            setConversationId(session.conversationId);
        }
    }, [session?.conversationId]);

    const handleStartEditTitle = () => {
        setTitleInput(sessionTitle);
        setIsEditingTitle(true);
    };

    const handleSaveTitle = async () => {
        const trimmed = titleInput.trim();
        setIsEditingTitle(false);
        if (trimmed && trimmed !== sessionTitle) {
            setSessionTitle(trimmed);
            setHasUserCustomTitle(true);
            const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
            if (mnemonic && conversationId) {
                await updateConversationTitle(mnemonic, conversationId, trimmed, 'oltp');
                setConversations(prev => prev.map(c =>
                    ((c.ConversationId || c.conversation_id) === conversationId)
                        ? { ...c, Title: trimmed, title: trimmed }
                        : c
                ));
            }
        }
    };

    const handleTitleKeyDown = (e) => {
        if (e.key === 'Enter') {
            handleSaveTitle();
        } else if (e.key === 'Escape') {
            setIsEditingTitle(false);
        }
    };

    const handleNewSession = async () => {
        const oldId = conversationId;
        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        const newId = generateConversationId('data', mnemonic, session?.userId || session?.user);
        setHasUserCustomTitle(false);
        setConversationId(newId);
        setSessionTitle('New Conversation...');
        setIsEditingTitle(false);
        setMessages([
            {
                role: 'assistant',
                text: t('chat.sessionReset'),
                steps: [],
                meta: t('chat.sessionResetMeta')
            }
        ]);
        if (oldId) {
            clearServerSession(mnemonic, oldId);
        }
    };

    const loadHistory = async (overridePreset, customFrom, customTo, customQuery, pageNum = 1) => {
        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        if (!mnemonic) return;
        setHistoryLoading(true);

        const preset = overridePreset !== undefined ? overridePreset : datePreset;
        let from = customFrom !== undefined ? customFrom : fromDate;
        let to = customTo !== undefined ? customTo : toDate;
        const q = customQuery !== undefined ? customQuery : historySearch;

        const now = new Date();
        const formatDateStr = (d) => d.toISOString().slice(0, 10);

        if (preset === 'today') {
            from = formatDateStr(now);
            to = formatDateStr(now);
        } else if (preset === '7d') {
            const past = new Date(now.getTime() - 7 * 24 * 60 * 60 * 1000);
            from = formatDateStr(past);
            to = formatDateStr(now);
        } else if (preset === '30d') {
            const past = new Date(now.getTime() - 30 * 24 * 60 * 60 * 1000);
            from = formatDateStr(past);
            to = formatDateStr(now);
        } else if (preset === 'all') {
            from = '';
            to = '';
        }

        const res = await fetchPastConversations(mnemonic, {
            fromDate: from,
            toDate: to,
            search: q,
            page: pageNum,
            pageSize: 20,
            sort: '-CreatedAt'
        });

        const list = Array.isArray(res) ? res : (res.records || []);
        setConversations(list);
        setHistoryPagination({
            page: res.page || pageNum,
            pageSize: res.page_size || 20,
            totalRecords: res.total_records !== undefined ? res.total_records : list.length,
            totalPages: res.total_pages !== undefined ? res.total_pages : (list.length > 0 ? 1 : 0),
            startRecord: res.start_record !== undefined ? res.start_record : (list.length > 0 ? 1 : 0),
            endRecord: res.end_record !== undefined ? res.end_record : list.length,
            hasNext: !!res.has_next,
            hasPrev: !!res.has_prev
        });
        setHistoryLoading(false);
    };

    const handleSelectConversation = async (conv) => {
        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        if (!conv || !mnemonic) return;

        const targetConvId = conv.ConversationId || conv.conversation_id || conv.Id || conv.id;
        setLoading(true);
        const exchanges = await fetchConversationThread(mnemonic, targetConvId);
        if (exchanges && exchanges.length > 0) {
            const loadedMessages = [];
            for (const ex of exchanges) {
                if (ex.Prompt) {
                    loadedMessages.push({
                        role: 'user',
                        text: ex.Prompt,
                        meta: ex.CreatedAt ? new Date(ex.CreatedAt).toLocaleTimeString() : ''
                    });
                }
                if (ex.Response) {
                    const stepMeta = ex.Steps || ex.steps || null;
                    const rawBullets = Array.isArray(stepMeta?.bullets) ? stepMeta.bullets : [];
                    const bullets = rawBullets.map((b) => (
                        typeof b === 'string'
                            ? { text: b, durationMs: 0, totalTokens: 0 }
                            : {
                                text: b.text || '',
                                durationMs: b.durationMs ?? b.duration_ms ?? 0,
                                totalTokens: b.totalTokens ?? b.total_tokens ?? 0,
                            }
                    )).filter((b) => b.text);

                    const rawTeds = Array.isArray(ex.ToolExecutions) ? ex.ToolExecutions : (Array.isArray(ex.tool_executions) ? ex.tool_executions : []);
                    const parsedResults = [];
                    for (const ted of rawTeds) {
                        const rawOut = ted?.Output ?? ted?.output;
                        if (!rawOut || typeof rawOut !== 'string') continue;
                        try {
                            const parsed = JSON.parse(rawOut);
                            if (parsed && typeof parsed === 'object') {
                                parsedResults.push(parsed);
                            }
                        } catch (_) {}
                    }
                    const replayEntities = extractEntitiesFromResults(parsedResults);

                    const totalTokens = stepMeta?.total_tokens || 0;
                    const inputTokens = stepMeta?.input_tokens || 0;
                    const outputTokens = stepMeta?.output_tokens || 0;
                    const durationMs = stepMeta?.duration_ms || 0;
                    const providerLabel = stepMeta?.provider ? `Central (${stepMeta.provider})` : 'Saved Conversation';
                    loadedMessages.push({
                        role: 'assistant',
                        text: ex.Response,
                        bullets,
                        entities: replayEntities,
                        totalTokens,
                        durationMs,
                        model: providerLabel,
                        metrics: {
                            input_tokens: inputTokens,
                            output_tokens: outputTokens,
                            total_tokens: totalTokens,
                            duration_ms: durationMs,
                        },
                        meta: durationMs ? `${providerLabel} • ${durationMs}ms` : providerLabel,
                    });
                }
            }
            setMessages(loadedMessages);
            if (conv.Title || conv.title) {
                setSessionTitle(conv.Title || conv.title);
                setHasUserCustomTitle(true);
            } else {
                setHasUserCustomTitle(false);
            }
            if (conv.ConversationId || conv.conversation_id) {
                setConversationId(conv.ConversationId || conv.conversation_id);
            }
        }
        setLoading(false);
        setHistoryOpen(false);
    };

    const handleDeleteConversation = async (e, convId) => {
        e.stopPropagation();
        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        if (!mnemonic || !convId) return;
        const ok = await deleteConversation(mnemonic, convId);
        if (ok) {
            setConversations(prev => prev.filter(c => (c.Id || c.id) !== convId));
        }
    };

    // Health check and tool sync
    useEffect(() => {
        let mounted = true;

        async function init() {
            const initialCached = getCachedTools();
            if (mounted) {
                const toolsList = selectedModule
                    ? initialCached.tools.filter(s => s.name === selectedModule)
                    : initialCached.tools;
                const flatTools = toolsList.flatMap(s => (s.tools || []).map(t => typeof t === 'string' ? { name: t, description: '' } : t));
                setToolCache({
                    count: flatTools.length,
                    tools: flatTools,
                    etag: initialCached.etag ? initialCached.etag.slice(0, 10) + '...' : 'none',
                    status: initialCached.fromCache ? 'Cached' : 'Uncached'
                });
            }

            const mnemonic = session?.tenantMnemonic;
            if (!mnemonic) return;
            const syncResult = await syncToolsWithServer(mnemonic, selectedModule || undefined);
            if (mounted && syncResult) {
                const toolsList = selectedModule
                    ? (syncResult.tools || []).filter(s => s.name === selectedModule)
                    : (syncResult.tools || []);
                const flatTools = toolsList.flatMap(s => (s.tools || []).map(t => typeof t === 'string' ? { name: t, description: '' } : t));
                setToolCache({
                    count: flatTools.length,
                    tools: flatTools,
                    etag: syncResult.etag ? syncResult.etag.slice(0, 10) + '...' : 'none',
                    status: syncResult.fromCache ? 'Cached' : 'Live Synced'
                });
            }
        }

        init();

        return () => {
            mounted = false;
        };
    }, [selectedModule, session?.tenantMnemonic]);

    useEffect(() => {
        messagesEndRef.current?.scrollIntoView({ behavior: 'smooth' });
    }, [messages, progressStatus]);

    /**
     * Normalizes a tool step whether returned as a string signature or an object.
     */
    const normalizeStep = (s) => {
        if (!s) return null;
        if (typeof s === 'object') {
            return {
                module: s.service_name || s.module || '',
                tool: s.tool_name || s.tool || '',
                args: s.args || {},
                raw: s
            };
        }
        if (typeof s === 'string') {
            const trimmedStr = s.trim();
            const parenOpen = trimmedStr.indexOf('(');
            const parenClose = trimmedStr.lastIndexOf(')');
            if (parenOpen > 0 && parenClose > parenOpen) {
                const target = trimmedStr.slice(0, parenOpen);
                const dotIdx = target.indexOf('.');
                const mod = dotIdx > 0 ? target.slice(0, dotIdx) : '';
                const tool = dotIdx > 0 ? target.slice(dotIdx + 1) : target;
                const argsStr = trimmedStr.slice(parenOpen + 1, parenClose);
                let argsObj = {};
                try {
                    argsObj = JSON.parse(argsStr);
                } catch (_) {
                    argsObj = { raw: argsStr };
                }
                return { module: mod, tool, args: argsObj, raw: s };
            }
            return { tool: trimmedStr, args: {}, raw: s };
        }
        return s;
    };

    /**
     * Translates tool calls into human-friendly, non-technical descriptions.
     */
    const getFriendlyToolDescription = (step) => {
        if (!step) return '';
        const tool = (step.tool || '').toLowerCase();
        const entity = step.args?.entity ? step.args.entity.toUpperCase() : '';
        const criteria = step.args?.criteria || step.args?.id || '';

        if (tool.includes('search')) {
            return `Searching ${entity || 'records'} library`;
        }
        if (tool.includes('fetch_by_id') && step.args?.id) {
            return `Fetching ${entity || 'record'} #${step.args.id}`;
        }
        if (tool.includes('fetch_by_criteria') || tool.includes('fetch_by_id')) {
            return `Querying ${entity || 'records'} ${criteria ? `(${criteria})` : ''}`.trim();
        }
        if (tool.includes('describe')) {
            return `Inspecting ${entity || 'entity'} schema`;
        }
        if (tool.includes('create')) {
            return `Creating ${entity || 'record'}`;
        }
        if (tool.includes('update')) {
            return `Updating ${entity || 'record'} #${step.args?.id || ''}`.trim();
        }
        if (tool.includes('delete')) {
            return `Deleting ${entity || 'record'} #${step.args?.id || ''}`.trim();
        }
        return `Executing ${step.tool || 'operation'}`;
    };

    /**
     * Extracts inspectable domain entity objects from structured execution results.
     * All entity names and data come directly from Pipeline.Execute - strictly no hardcoded entity fallbacks.
     */
    const extractEntitiesFromResults = (stepResults) => {
        if (!Array.isArray(stepResults) || stepResults.length === 0) return [];
        const entitiesFound = [];
        const seenKeys = new Set();

        for (const resItem of stepResults) {
            if (!resItem || resItem.error) continue;
            // Respect structured flags from backend if present
            if (resItem.kind === 'schema' || resItem.kind === 'mutation') continue;
            if (resItem.hasOwnProperty('is_result') && !resItem.is_result) continue;

            // Fallback guard for schema introspection
            const tool = (resItem.tool_name || resItem.tool || '').toLowerCase();
            if (tool.includes('describe')) continue;

            const data = resItem.data;
            if (!data) continue;

            // Ignore schema metadata objects
            if (typeof data === 'object' && (data.attributes_pascal_case || data.attributes)) {
                continue;
            }

            const inferredEntity = resItem.entity || resItem.args?.entity || '';

            const isPaged = data && typeof data === 'object' && (
                'records' in data ||
                'total_records' in data ||
                'total_pages' in data
            );
            const actualRows = isPaged
                ? (Array.isArray(data.records) ? data.records : [])
                : (Array.isArray(data) ? data : (Array.isArray(data?.Payload) ? data.Payload : null));

            // If step is a /library search projection, bundle as a projection grid item
            const isLibrarySearch = (resItem.tool_name || '').includes('search') ||
                (actualRows && actualRows.length > 0 && Object.keys(actualRows[0] || {}).some(k => k.includes('.')));

            if (isLibrarySearch && actualRows && actualRows.length > 0) {
                const rootEntity = resItem.args?.search_spec?.root?.type || resItem.entity || '';
                const total = isPaged ? data.total_records : actualRows.length;
                const page = isPaged ? data.page : 1;
                const totalPages = isPaged ? data.total_pages : 1;
                entitiesFound.push({
                    id: `projection_${Date.now()}_${resItem.service_name || 'lib'}`,
                    isProjection: true,
                    type: 'projection',
                    rows: actualRows,
                    pagedData: isPaged ? data : null,
                    rootEntity: rootEntity,
                    searchSpec: resItem.args?.search_spec || null,
                    criteria: resItem.args?.criteria || null,
                    module: resItem.module || resItem.args?.module || selectedModule || session?.activeModule,
                    title: `${rootEntity ? `${rootEntity} ` : ''}Results (${actualRows.length} records${isPaged && total ? ` of ${total}` : ''})`,
                    desc: isPaged
                        ? `Page ${page} of ${totalPages} (${total} total records across joined tables)`
                        : `${actualRows.length} rows returned across joined tables`
                });
                continue;
            }

            const processRecord = (item) => {
                if (!item || typeof item !== 'object') return null;
                if (item.attributes_pascal_case || item.attributes || 'total_records' in item) return null;
                const presentation = deriveRecordPresentation(item, inferredEntity);
                const uniqueKey = `${presentation.entity}_${presentation.id}`;
                if (seenKeys.has(uniqueKey)) return null;
                seenKeys.add(uniqueKey);
                return presentation;
            };

            if (actualRows) {
                if (actualRows.length > 3) {
                    const entityDisplayName = inferredEntity
                        ? inferredEntity.charAt(0).toUpperCase() + inferredEntity.slice(1)
                        : 'Record';
                    const total = isPaged ? data.total_records : actualRows.length;
                    entitiesFound.push({
                        id: `projection_${Date.now()}_${resItem.service_name || 'grid'}`,
                        isProjection: true,
                        type: 'projection',
                        rows: actualRows,
                        pagedData: isPaged ? data : null,
                        rootEntity: entityDisplayName,
                        searchSpec: resItem.args?.search_spec || null,
                        criteria: resItem.args?.criteria || null,
                        module: resItem.module || resItem.args?.module || selectedModule || session?.activeModule,
                        title: `${entityDisplayName} Results (${actualRows.length} records${isPaged && total ? ` of ${total}` : ''})`,
                        desc: `${actualRows.length} matching records found`
                    });
                } else {
                    entitiesFound.push(...actualRows.map(processRecord).filter(Boolean));
                }
            } else if (!isPaged && typeof data === 'object') {
                if (data.Payload && typeof data.Payload === 'object') {
                    const p = processRecord(data.Payload);
                    if (p) entitiesFound.push(p);
                } else {
                    const single = processRecord(data);
                    if (single) entitiesFound.push(single);
                }
            }
        }

        return entitiesFound;
    };

    const handleOpenEntityInWorkspace = async (entitySpec) => {
        const schema = getCachedTableSchema(entitySpec.entity) || getCachedTableSchema(entitySpec.rootEntity);
        const targetModule = entitySpec.module || schema?.module || selectedModule || session?.activeModule;
        if (!targetModule) {
            console.error(`Cannot open tab: missing module context for "${entitySpec.entity || entitySpec.title}".`);
            return;
        }

        if (entitySpec.isProjection) {
            emitOpenEntityTab({
                id: entitySpec.id,
                title: entitySpec.title,
                type: 'projection',
                isProjection: true,
                rows: entitySpec.rows,
                pagedData: entitySpec.pagedData,
                rootEntity: entitySpec.rootEntity,
                searchSpec: entitySpec.searchSpec,
                criteria: entitySpec.criteria,
                module: targetModule
            });
            return;
        }

        const targetEntity = (entitySpec.entity || '').toLowerCase();
        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        let freshData = entitySpec.raw;

        // Whenever an entity is looked up, fetch it afresh from the server
        if (entitySpec.id && mnemonic && targetEntity) {
            try {
                const resp = await fetch(`/api/${mnemonic}/s/${targetModule}/${targetEntity}/${encodeURIComponent(entitySpec.id)}`, {
                    headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                    credentials: 'include'
                });
                if (resp.ok) {
                    freshData = await resp.json();
                }
            } catch (err) {
                console.warn('Failed to fetch fresh entity data, using snapshot:', err);
            }
        }

        emitOpenEntityTab({
            id: `${entitySpec.entity}_${entitySpec.id}`,
            entity: entitySpec.entity,
            module: targetModule,
            title: entitySpec.title,
            data: freshData
        });
    };

    const handleSend = async (e) => {
        e.preventDefault();
        const trimmed = query.trim();
        const currentImage = attachedImage;
        if ((!trimmed && !currentImage) || loading) return;

        if (isListening) {
            stopVoiceInput();
        }

        const effectivePrompt = currentImage
            ? (trimmed ? `${trimmed} [Attached Scanned Image: ${currentImage.fileName || 'scan.jpg'}]` : 'Please analyze and extract data from this attached scanned document/image.')
            : trimmed;

        const mnemonic = session?.tenantMnemonic || getTenantMnemonic();
        const streamId = `stream_${Date.now()}_${Math.random().toString(36).slice(2, 7)}`;
        const userMsg = {
            role: 'user',
            text: trimmed || (currentImage ? '📷 [Scanned Document / Photo]' : ''),
            image: currentImage?.dataUrl,
            time: new Date().toLocaleTimeString()
        };
        const placeholderBotMsg = {
            streamId,
            role: 'assistant',
            isStreaming: true,
            bullets: [],
            text: '',
            steps: []
        };
        setMessages(prev => [...prev, userMsg, placeholderBotMsg]);
        setQuery('');
        setAttachedImage(null);
        setLoading(true);
        setProgressStatus('Thinking...');

        try {
            const result = await runLocalAgentQuery({
                query: effectivePrompt,
                title: hasUserCustomTitle ? sessionTitle : defaultConversationTitle(effectivePrompt),
                mnemonic: mnemonic,
                user: session?.userId || session?.user || 'user',
                currentModule: selectedModule || undefined,
                conversationId: conversationId,
                onProgress: (statusUpdate) => {
                    if (statusUpdate && typeof statusUpdate === 'object' && statusUpdate.type === 'step' && statusUpdate.bullet) {
                        const stepEntry = {
                            text: statusUpdate.bullet,
                            durationMs: statusUpdate.duration_ms || 0,
                            totalTokens: statusUpdate.total_tokens || 0
                        };
                        setMessages(prev => prev.map(m => {
                            if (m.streamId !== streamId) return m;
                            const existing = m.bullets || [];
                            const last = existing[existing.length - 1];
                            const lastText = typeof last === 'string' ? last : last?.text;
                            if (lastText === stepEntry.text) return m;
                            return { ...m, bullets: [...existing, stepEntry] };
                        }));
                        setProgressStatus(statusUpdate.bullet);
                    } else if (typeof statusUpdate === 'string') {
                        setProgressStatus(statusUpdate);
                    } else if (statusUpdate && typeof statusUpdate === 'object') {
                        if (statusUpdate.text) {
                            setProgressStatus(statusUpdate.text);
                        } else if (statusUpdate.type === 'tool_exec') {
                            setProgressStatus(`Executing ${statusUpdate.tool || 'tool'}...`);
                        } else if (statusUpdate.type === 'tool_result') {
                            setProgressStatus(`Processing ${statusUpdate.tool || 'tool'} results...`);
                        }
                    }
                }
            });

            const resolvedTitle = result.title || result.metrics?.title;
            if (resolvedTitle && !hasUserCustomTitle) {
                setSessionTitle(resolvedTitle);
                setConversations(prev => prev.map(c =>
                    ((c.ConversationId || c.conversation_id) === conversationId)
                        ? { ...c, Title: resolvedTitle, title: resolvedTitle }
                        : c
                ));
            }

            // 1. Normalize operations from steps or metrics.tool_calls
            const rawOps = (result.steps && result.steps.length > 0)
                ? result.steps
                : ((result.metrics && result.metrics.tool_calls) || []);
            const normalizedSteps = rawOps.map(normalizeStep).filter(Boolean);

            // 2. Discover entities directly from structured Pipeline.Execute results (zero hardcoded entities)
            const structuredResults = result.results || [];
            const entitiesFound = extractEntitiesFromResults(structuredResults);

            // 3. Fallback: If no structured results produced by tool in this turn (e.g. conversational answer),
            // check if user asked to view/open previous entity, or if reply mentions entity (ID: X)
            const hasQueryOrMutation = structuredResults.some(r => r && (r.kind === 'query' || r.kind === 'mutation'));
            if (entitiesFound.length === 0 && !hasQueryOrMutation) {
                const isViewIntent = /\b(view|open|show|inspect|display|check)\b/i.test(trimmed);
                const lastMsgWithEntities = [...messages].reverse().find(m => m.entities && m.entities.length > 0);

                if (isViewIntent && lastMsgWithEntities && lastMsgWithEntities.entities.length > 0) {
                    const candidate = lastMsgWithEntities.entities[0];
                    entitiesFound.push(candidate);
                    handleOpenEntityInWorkspace(candidate);
                } else {
                    const replyText = result.reply || result.response || '';
                    const idMatch = replyText.match(/\b([a-zA-Z]{3,20})\b[^\n]*?\((?:ID|id):\s*([0-9a-zA-Z_-]+)\)/i) ||
                                    replyText.match(/\b([a-zA-Z]{3,20})\b\s+#([0-9a-zA-Z_-]+)/i);
                    if (idMatch) {
                        const entCandidate = idMatch[1].toLowerCase().replace(/s$/, '');
                        const entId = idMatch[2];
                        const entSchema = getCachedTableSchema(entCandidate);
                        const targetModule = entSchema?.module || selectedModule || session?.activeModule;
                        if (targetModule) {
                            fetch(`/api/${mnemonic}/s/${targetModule}/${entCandidate}/${encodeURIComponent(entId)}`, {
                                headers: { 'Accept': 'application/json' },
                                credentials: 'include'
                            }).then(async resp => {
                                if (resp.ok) {
                                    const recordData = await resp.json();
                                    const presentation = deriveRecordPresentation(recordData, entCandidate);
                                    handleOpenEntityInWorkspace(presentation);
                                }
                            }).catch(e => console.warn('Could not auto-fetch entity from text mention:', e));
                        }
                    }
                }
            } else {
                // Only auto-open if user explicitly expressed view/open intent for a single record.
                // On searches or queries returning multiple items, leave tabs unopened until user clicks a result link.
                const isExplicitViewIntent = /\b(view|open|show|inspect|display|focus)\b/i.test(trimmed);
                if (isExplicitViewIntent && entitiesFound.length === 1) {
                    handleOpenEntityInWorkspace(entitiesFound[0]);
                }
            }

            const botMsg = {
                role: 'assistant',
                isStreaming: false,
                text: result.reply || result.response || '(No response received)',
                operations: normalizedSteps,
                entities: entitiesFound,
                totalTokens: result.totalTokens || result.metrics?.total_tokens || 0,
                durationMs: result.durationMs || result.metrics?.duration_ms || 0,
                model: result.model || 'Server Agent',
                metrics: result.metrics || null,
                meta: `${result.model || 'Server Agent'} • ${result.durationMs || result.metrics?.duration_ms || 0}ms`
            };
            setMessages(prev => prev.map(m =>
                m.streamId === streamId
                    ? { ...botMsg, bullets: m.bullets || [] }
                    : m
            ));
        } catch (err) {
            let cleanMsg = err.message || 'An unexpected error occurred while communicating with the agent.';
            cleanMsg = cleanMsg.replace(/^Central Agent returned HTTP \d+:\s*/i, '');
            if (cleanMsg.startsWith('{') && cleanMsg.endsWith('}')) {
                try {
                    const parsed = JSON.parse(cleanMsg);
                    if (parsed.error) cleanMsg = parsed.error;
                } catch (_) {}
            }
            setMessages(prev => prev.map(m =>
                m.streamId === streamId
                    ? {
                        role: 'assistant',
                        isError: true,
                        text: cleanMsg,
                        steps: [],
                        meta: 'Alert'
                    }
                    : m
            ));
        } finally {
            setLoading(false);
            setProgressStatus('');
        }
    };

    if (!isOpen) return null;

    if (isMinimized) {
        return (
            <div className="chat-minimized-tray">
                <span style={{ fontSize: '14px' }}>💬</span>
                <span style={{ fontSize: '12px', color: 'var(--text-primary, #0f172a)', whiteSpace: 'nowrap', fontWeight: 600 }}>
                    {t('app.jeeboombaaBtn')}
                </span>
                <button
                    type="button"
                    onClick={() => setIsMinimized && setIsMinimized(false)}
                    className="chat-restore-btn"
                >
                    Restore
                </button>
            </div>
        );
    }

    const isLocal = engineStatus.mode === 'local';
    const modeTitle = isLocal ? t('chat.statusLocal') : t('chat.statusRemote');
    const modeBorder = isLocal ? '#10b981' : 'var(--accent, #2563eb)';
    const modeIcon = isLocal ? '⚡' : '🌐';
    const modeColor = engineStatus.online ? '#10b981' : '#ef4444';

    const toolsTooltip = toolCache.tools && toolCache.tools.length > 0
        ? toolCache.tools.map(t => `${t.name}${t.description ? `: ${t.description}` : ''}`).join('\n')
        : `Tools: ${toolCache.count}`;

    return (
        <aside
            className={`jeeboombaa-column ${isFullscreen ? 'fullscreen' : ''}`}
            style={{
                display: 'flex',
                flexDirection: 'column',
                height: isFullscreen ? '100vh' : '100%',
                maxHeight: isFullscreen ? '100vh' : '100%',
                backgroundColor: 'var(--bg-primary)',
                borderLeft: '1px solid var(--border-color)',
                zIndex: isFullscreen ? 1000 : 10,
                position: isFullscreen ? 'fixed' : 'relative',
                top: isFullscreen ? 0 : 'auto',
                left: isFullscreen ? 0 : 'auto',
                right: 0,
                bottom: 0,
                width: isFullscreen ? '100vw' : `${chatWidth}px`,
                minWidth: isFullscreen ? '100vw' : '340px',
                maxWidth: isFullscreen ? '100vw' : 'calc(100vw - 280px)',
                boxShadow: isFullscreen ? '0 0 24px rgba(0,0,0,0.2)' : '-2px 0 8px rgba(0,0,0,0.03)',
                overflow: 'hidden',
                transition: isResizing ? 'none' : 'width 0.2s ease, transform 0.25s ease'
            }}
        >
            {!isFullscreen && (
                <div
                    className={`jeeboombaa-resize-handle ${isResizing ? 'active' : ''}`}
                    onMouseDown={handleResizeMouseDown}
                    title="Drag to resize chat panel"
                />
            )}
            {/* Header Toolbar */}
            <div className="chat-header-bar">
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', minWidth: 0, overflow: 'visible' }}>
                    <span
                        title={modeTitle}
                        style={{
                            fontSize: '15px',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            width: '26px',
                            height: '26px',
                            borderRadius: '50%',
                            background: 'var(--bg-primary, #ffffff)',
                            boxShadow: '0 1px 3px rgba(0,0,0,0.1)',
                            border: `1px solid ${modeBorder}`,
                            flexShrink: 0
                        }}
                    >
                        {modeIcon}
                    </span>
                    <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', minWidth: 0 }}>
                            <strong style={{ fontSize: 'var(--font-size-md, 0.8125rem)', color: 'var(--text-primary, #0f172a)', whiteSpace: 'nowrap' }}>
                                {t('app.jeeboombaaBtn')}
                            </strong>
                            {selectedModule && (
                                <span style={{
                                    background: 'var(--bg-primary, #ffffff)',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    color: 'var(--tenant-badge-text, #1d4ed8)',
                                    padding: '1px 5px',
                                    borderRadius: '4px',
                                    fontSize: '0.625rem',
                                    fontWeight: 700,
                                    fontFamily: 'monospace',
                                    whiteSpace: 'nowrap'
                                }}>
                                    {selectedModule.toUpperCase()}
                                </span>
                            )}
                            <span
                                title={`Status: ${engineStatus.online ? t('chat.statusReady') : t('chat.statusOffline')} • Mode: ${modeTitle}`}
                                style={{
                                    width: '7px',
                                    height: '7px',
                                    borderRadius: '50%',
                                    backgroundColor: modeColor,
                                    display: 'inline-block',
                                    flexShrink: 0
                                }}
                            />
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '5px', marginTop: '1px', fontSize: 'var(--font-size-xs, 0.6875rem)', minWidth: 0 }}>
                            {/* Tools badge with hover popover */}
                            <div className="tools-badge-container">
                                <span className="tools-badge-text" title={toolsTooltip}>
                                    Tools ({toolCache.count})
                                </span>
                                {toolCache.tools && toolCache.tools.length > 0 && (
                                    <div className="tools-hover-popover">
                                        <div className="tools-popover-header">
                                            Available Tools ({toolCache.count})
                                        </div>
                                        <div className="tools-popover-list">
                                            {toolCache.tools.map((tl, i) => (
                                                <div key={i} className="tools-popover-item">
                                                    <div className="tools-popover-name">{tl.name}</div>
                                                    {tl.description && (
                                                        <div className="tools-popover-desc">{tl.description}</div>
                                                    )}
                                                </div>
                                            ))}
                                        </div>
                                    </div>
                                )}
                            </div>

                            <span style={{ color: 'var(--text-muted)', fontSize: '0.625rem' }}>•</span>

                            {/* Click-to-edit Session Name */}
                            {isEditingTitle ? (
                                <input
                                    type="text"
                                    className="chat-session-title-input"
                                    value={titleInput}
                                    onChange={(e) => setTitleInput(e.target.value)}
                                    onBlur={handleSaveTitle}
                                    onKeyDown={handleTitleKeyDown}
                                    autoFocus
                                    maxLength={128}
                                />
                            ) : (
                                <span
                                    className="chat-session-title-clickable"
                                    onClick={handleStartEditTitle}
                                    title="Click to rename session"
                                >
                                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                        {sessionTitle}
                                    </span>
                                    <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" style={{ flexShrink: 0, opacity: 0.6, marginLeft: '2px' }}>
                                        <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
                                        <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
                                    </svg>
                                </span>
                            )}
                        </div>
                    </div>
                </div>

                {/* Right Actions: History, New Session, Fullscreen Toggle, Minimize, Close */}
                <div style={{ display: 'flex', alignItems: 'center', gap: '4px', flexShrink: 0 }}>
                    <button
                        onClick={() => {
                            setHistoryOpen(prev => !prev);
                            if (!historyOpen) {
                                loadHistory();
                            }
                        }}
                        title="Conversation History"
                        aria-label="Conversation History"
                        className={`chat-tool-btn ${historyOpen ? 'active' : ''}`}
                        style={{ padding: '0.2rem 0.45rem', display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                            <circle cx="12" cy="12" r="10" />
                            <polyline points="12 6 12 12 16 14" />
                        </svg>
                    </button>
                    <button
                        onClick={handleNewSession}
                        title={t('chat.btnNewSession')}
                        aria-label={t('chat.btnNewSession')}
                        className="chat-tool-btn"
                        style={{ padding: '0.2rem 0.45rem', display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                            <line x1="12" y1="5" x2="12" y2="19" />
                            <line x1="5" y1="12" x2="19" y2="12" />
                        </svg>
                    </button>
                    <button
                        onClick={() => setIsFullscreen && setIsFullscreen(p => !p)}
                        title={isFullscreen ? t('chat.btnDock') : t('chat.btnFullscreen')}
                        aria-label={isFullscreen ? t('chat.btnDock') : t('chat.btnFullscreen')}
                        className="chat-tool-btn"
                        style={{ padding: '0.2rem 0.45rem', display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
                    >
                        {isFullscreen ? (
                            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                <path d="M8 3v3a2 2 0 0 1-2 2H3m18 0h-3a2 2 0 0 1-2-2V3m0 18v-3a2 2 0 0 1 2-2h3M3 16h3a2 2 0 0 1 2 2v3" />
                            </svg>
                        ) : (
                            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
                            </svg>
                        )}
                    </button>
                    <button
                        onClick={() => {
                            if (setIsMinimized) setIsMinimized(true);
                        }}
                        title="Minimize chat"
                        aria-label="Minimize chat"
                        className="chat-tool-btn"
                        style={{ padding: '0.2rem 0.45rem', display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round">
                            <line x1="5" y1="12" x2="19" y2="12" />
                        </svg>
                    </button>
                    <button
                        onClick={() => {
                            if (setIsFullscreen) setIsFullscreen(false);
                            if (setIsOpen) setIsOpen(false);
                        }}
                        title={t('chat.btnClose')}
                        aria-label={t('chat.btnClose')}
                        className="modal-close-btn"
                        style={{ display: 'inline-flex', alignItems: 'center', justifyContent: 'center', padding: '0 0.2rem' }}
                    >
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
                            <line x1="18" y1="6" x2="6" y2="18" />
                            <line x1="6" y1="6" x2="18" y2="18" />
                        </svg>
                    </button>
                </div>
            </div>

            {/* Collapsible History Drawer / Filter Panel */}
            {historyOpen && (
                <div style={{
                    maxHeight: '340px',
                    borderBottom: '2px solid var(--border-color, #cbd5e1)',
                    background: 'var(--bg-primary, #ffffff)',
                    display: 'flex',
                    flexDirection: 'column',
                    boxShadow: '0 4px 6px -1px rgba(0, 0, 0, 0.1)',
                    flexShrink: 0
                }}>
                    {/* Filter & Search Header */}
                    <div style={{ padding: '8px 12px', borderBottom: '1px solid var(--border-subtle, #f1f5f9)', display: 'flex', flexDirection: 'column', gap: '6px' }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                            <input
                                type="text"
                                placeholder="Search past conversations..."
                                value={historySearch}
                                onChange={(e) => {
                                    setHistorySearch(e.target.value);
                                    loadHistory(undefined, undefined, undefined, e.target.value);
                                }}
                                style={{
                                    flex: 1,
                                    padding: '4px 8px',
                                    borderRadius: '4px',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    fontSize: 'var(--font-size-xs, 0.6875rem)',
                                    color: 'var(--text-primary, #0f172a)',
                                    background: 'var(--bg-secondary, #f8fafc)'
                                }}
                            />
                            <button
                                onClick={() => loadHistory()}
                                title="Refresh"
                                aria-label="Refresh conversations"
                                style={{
                                    background: 'var(--bg-secondary, #f1f5f9)',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    borderRadius: '4px',
                                    padding: '4px 7px',
                                    display: 'inline-flex',
                                    alignItems: 'center',
                                    justifyContent: 'center',
                                    cursor: 'pointer',
                                    color: 'var(--text-secondary)'
                                }}
                            >
                                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                    <polyline points="23 4 23 10 17 10" />
                                    <polyline points="1 20 1 14 7 14" />
                                    <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
                                </svg>
                            </button>
                        </div>

                        {/* Date Range Presets */}
                        <div style={{ display: 'flex', alignItems: 'center', gap: '4px', flexWrap: 'wrap' }}>
                            {[
                                { id: 'all', label: 'All Time' },
                                { id: 'today', label: 'Today' },
                                { id: '7d', label: 'Last 7 Days' },
                                { id: '30d', label: 'Last 30 Days' },
                                { id: 'custom', label: 'Custom' }
                            ].map(p => (
                                <button
                                    key={p.id}
                                    onClick={() => {
                                        setDatePreset(p.id);
                                        loadHistory(p.id);
                                    }}
                                    style={{
                                        padding: '2px 6px',
                                        borderRadius: '3px',
                                        fontSize: 'var(--font-size-xs, 0.6875rem)',
                                        fontWeight: 600,
                                        cursor: 'pointer',
                                        border: datePreset === p.id ? '1px solid var(--tenant-badge-text, #1d4ed8)' : '1px solid var(--border-color, #cbd5e1)',
                                        background: datePreset === p.id ? 'var(--tenant-badge-bg, #eff6ff)' : 'transparent',
                                        color: datePreset === p.id ? 'var(--tenant-badge-text, #1d4ed8)' : 'var(--text-secondary, #475569)'
                                    }}
                                >
                                    {p.label}
                                </button>
                            ))}
                        </div>

                        {/* Custom Date Pickers */}
                        {datePreset === 'custom' && (
                            <div style={{ display: 'flex', alignItems: 'center', gap: '6px', fontSize: 'var(--font-size-xs, 0.6875rem)', color: 'var(--text-secondary)' }}>
                                <span>From:</span>
                                <input
                                    type="date"
                                    value={fromDate}
                                    onChange={(e) => {
                                        setFromDate(e.target.value);
                                        loadHistory('custom', e.target.value, toDate);
                                    }}
                                    style={{
                                        padding: '2px 4px',
                                        borderRadius: '4px',
                                        border: '1px solid var(--border-color, #cbd5e1)',
                                        fontSize: 'var(--font-size-xs, 0.6875rem)'
                                    }}
                                />
                                <span>To:</span>
                                <input
                                    type="date"
                                    value={toDate}
                                    onChange={(e) => {
                                        setToDate(e.target.value);
                                        loadHistory('custom', fromDate, e.target.value);
                                    }}
                                    style={{
                                        padding: '2px 4px',
                                        borderRadius: '4px',
                                        border: '1px solid var(--border-color, #cbd5e1)',
                                        fontSize: 'var(--font-size-xs, 0.6875rem)'
                                    }}
                                />
                            </div>
                        )}
                    </div>

                    {/* Sliding Window Status Bar */}
                    <div style={{
                        padding: '4px 10px',
                        background: 'var(--bg-secondary, #f8fafc)',
                        borderBottom: '1px solid var(--border-color, #e2e8f0)',
                        fontSize: 'var(--font-size-xs, 0.6875rem)',
                        color: 'var(--text-secondary, #475569)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between'
                    }}>
                        <span>
                            {historyPagination.totalRecords > 0
                                ? `Showing ${historyPagination.startRecord}–${historyPagination.endRecord} of ${historyPagination.totalRecords}`
                                : '0 conversations'}
                        </span>
                        {historyPagination.totalPages > 1 && (
                            <span style={{ fontWeight: 600 }}>
                                Page {historyPagination.page} of {historyPagination.totalPages}
                            </span>
                        )}
                    </div>

                    {/* Conversations List */}
                    <div style={{ flex: 1, overflowY: 'auto', padding: '6px 8px', display: 'flex', flexDirection: 'column', gap: '4px' }}>
                        {historyLoading ? (
                            <div style={{ padding: '12px', textAlign: 'center', fontSize: '11px', color: 'var(--text-muted)' }}>
                                Loading past conversations...
                            </div>
                        ) : conversations.length === 0 ? (
                            <div style={{ padding: '12px', textAlign: 'center', fontSize: '11px', color: 'var(--text-muted)' }}>
                                No conversations found for the selected time range.
                            </div>
                        ) : (
                            conversations.map(c => {
                                const convId = c.Id || c.id;
                                const extConvId = c.ConversationId || c.conversation_id || convId;
                                const isCurrent = extConvId === conversationId;
                                return (
                                    <div
                                        key={convId}
                                        onClick={() => handleSelectConversation(c)}
                                        style={{
                                            padding: '6px 8px',
                                            borderRadius: '4px',
                                            cursor: 'pointer',
                                            background: isCurrent ? 'var(--tenant-badge-bg, #eff6ff)' : 'var(--bg-secondary, #f8fafc)',
                                            border: `1px solid ${isCurrent ? 'var(--tenant-badge-text, #1d4ed8)' : 'var(--border-subtle, #e2e8f0)'}`,
                                            display: 'flex',
                                            alignItems: 'center',
                                            justifyContent: 'space-between',
                                            gap: '8px'
                                        }}
                                        title={`Conversation: ${extConvId}`}
                                    >
                                        <div style={{ flex: 1, minWidth: 0 }}>
                                            <div style={{
                                                fontSize: 'var(--font-size-xs, 0.6875rem)',
                                                fontWeight: 600,
                                                color: 'var(--text-primary, #0f172a)',
                                                whiteSpace: 'nowrap',
                                                overflow: 'hidden',
                                                textOverflow: 'ellipsis'
                                            }}>
                                                {c.Title || 'Conversation'}
                                            </div>
                                            <div style={{ fontSize: '0.625rem', color: 'var(--text-muted, #64748b)', fontFamily: 'monospace' }}>
                                                {c.CreatedAt ? formatDate(c.CreatedAt) + ' ' + formatTime(c.CreatedAt) : ''}
                                            </div>
                                        </div>
                                        {isEntityDeletable('Conversation') && (
                                            <button
                                                onClick={(e) => handleDeleteConversation(e, convId)}
                                                title="Delete conversation"
                                                aria-label="Delete conversation"
                                                style={{
                                                    background: 'transparent',
                                                    border: 'none',
                                                    cursor: 'pointer',
                                                    color: 'var(--text-muted)',
                                                    padding: '2px 4px',
                                                    borderRadius: '3px',
                                                    display: 'inline-flex',
                                                    alignItems: 'center',
                                                    justifyContent: 'center'
                                                }}
                                            >
                                                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                    <polyline points="3 6 5 6 21 6" />
                                                    <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
                                                </svg>
                                            </button>
                                        )}
                                    </div>
                                );
                            })
                        )}
                    </div>

                    {/* Bottom Pagination Bar */}
                    {historyPagination.totalPages > 1 && (
                        <div style={{
                            padding: '6px 8px',
                            borderTop: '1px solid var(--border-color, #e2e8f0)',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            gap: '6px',
                            background: 'var(--bg-primary, #ffffff)'
                        }}>
                            <button
                                onClick={() => loadHistory(undefined, undefined, undefined, undefined, 1)}
                                disabled={!historyPagination.hasPrev || historyLoading}
                                style={{
                                    padding: '2px 6px',
                                    borderRadius: '3px',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    background: 'var(--bg-secondary, #f8fafc)',
                                    cursor: historyPagination.hasPrev ? 'pointer' : 'default',
                                    opacity: historyPagination.hasPrev ? 1 : 0.4,
                                    fontSize: 'var(--font-size-xs, 0.6875rem)'
                                }}
                                title="First page"
                            >
                                ⏮
                            </button>
                            <button
                                onClick={() => loadHistory(undefined, undefined, undefined, undefined, historyPagination.page - 1)}
                                disabled={!historyPagination.hasPrev || historyLoading}
                                style={{
                                    padding: '2px 8px',
                                    borderRadius: '3px',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    background: 'var(--bg-secondary, #f8fafc)',
                                    cursor: historyPagination.hasPrev ? 'pointer' : 'default',
                                    opacity: historyPagination.hasPrev ? 1 : 0.4,
                                    fontSize: 'var(--font-size-xs, 0.6875rem)',
                                    fontWeight: 600
                                }}
                            >
                                ◀ Prev
                            </button>
                            <span style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600, color: 'var(--text-secondary)' }}>
                                {historyPagination.page} / {historyPagination.totalPages}
                            </span>
                            <button
                                onClick={() => loadHistory(undefined, undefined, undefined, undefined, historyPagination.page + 1)}
                                disabled={!historyPagination.hasNext || historyLoading}
                                style={{
                                    padding: '2px 8px',
                                    borderRadius: '3px',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    background: 'var(--bg-secondary, #f8fafc)',
                                    cursor: historyPagination.hasNext ? 'pointer' : 'default',
                                    opacity: historyPagination.hasNext ? 1 : 0.4,
                                    fontSize: 'var(--font-size-xs, 0.6875rem)',
                                    fontWeight: 600
                                }}
                            >
                                Next ▶
                            </button>
                            <button
                                onClick={() => loadHistory(undefined, undefined, undefined, undefined, historyPagination.totalPages)}
                                disabled={!historyPagination.hasNext || historyLoading}
                                style={{
                                    padding: '2px 6px',
                                    borderRadius: '3px',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    background: 'var(--bg-secondary, #f8fafc)',
                                    cursor: historyPagination.hasNext ? 'pointer' : 'default',
                                    opacity: historyPagination.hasNext ? 1 : 0.4,
                                    fontSize: 'var(--font-size-xs, 0.6875rem)'
                                }}
                                title="Last page"
                            >
                                ⏭
                            </button>
                        </div>
                    )}
                </div>
            )}

            {/* Messages Body */}
            <div className="chat-messages-container">
                {messages.map((m, i) => {
                    if (m.isError) {
                        return (
                            <div
                                key={i}
                                className="chat-error-card"
                                style={{ maxWidth: isFullscreen ? '75%' : '90%' }}
                            >
                                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', fontWeight: 600, color: '#dc2626' }}>
                                    <span style={{ fontSize: '15px' }}>⚠️</span>
                                    <span>Unable to complete request</span>
                                </div>
                                <div style={{ color: 'var(--text-primary, #374151)', fontSize: '12.5px', whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                                    {m.text}
                                </div>
                                <div style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', color: '#9ca3af', marginTop: '2px' }}>
                                    Please verify the system status or try rephrasing your prompt.
                                </div>
                            </div>
                        );
                    }
                    const projectionEntity = m.entities?.find(e => e.isProjection);
                    const singleEntities = m.entities?.filter(e => !e.isProjection) || [];
                    const taskBullets = (m.bullets && m.bullets.length > 0)
                        ? m.bullets.map(b => typeof b === 'string' ? { text: b, durationMs: 0, totalTokens: 0 } : b)
                        : ((m.operations && m.operations.length > 0)
                            ? m.operations
                            : (m.steps ? m.steps.map(normalizeStep).filter(Boolean) : [])
                        ).map(op => {
                            const desc = getFriendlyToolDescription(op);
                            const text = desc.length >= 50 ? `${desc.slice(0, 47)}..` : desc;
                            return { text, durationMs: 0, totalTokens: 0 };
                        });
                    const showTaskHeader = m.role === 'assistant' && (m.isStreaming || taskBullets.length > 0);
                    const lastTaskBullet = taskBullets.length > 0 ? taskBullets[taskBullets.length - 1].text : 'Thinking...';
                    const formatStepStats = (tok, ms) => {
                        const parts = [];
                        if (tok > 0) parts.push(`${tok} tok`);
                        if (ms > 0) parts.push(`${ms}ms`);
                        return parts.length > 0 ? ` (${parts.join(' / ')})` : '';
                    };
                    const showBotBubble = m.role === 'user' || !m.isStreaming || Boolean(m.text || m.image || projectionEntity || singleEntities.length > 0 || m.meta);

                    const bubbleContent = (
                        <>
                            {m.image && (
                                <div style={{ marginBottom: '8px' }}>
                                    <img
                                        src={m.image}
                                        alt="Scanned attachment"
                                        style={{
                                            maxWidth: '100%',
                                            maxHeight: '180px',
                                            borderRadius: '6px',
                                            border: '1px solid rgba(255,255,255,0.3)',
                                            display: 'block',
                                            cursor: 'pointer'
                                        }}
                                        onClick={() => window.open(m.image, '_blank')}
                                        title="Click to view full image"
                                    />
                                </div>
                            )}
                            {(!m.isStreaming || m.text) && (projectionEntity ? (
                                <div
                                    onClick={() => handleOpenEntityInWorkspace(projectionEntity)}
                                    style={{
                                        cursor: 'pointer',
                                        color: 'var(--accent, #1d4ed8)',
                                        textDecoration: 'underline',
                                        fontWeight: 500,
                                        whiteSpace: 'pre-wrap',
                                        wordBreak: 'break-word'
                                    }}
                                    title={`Click to open ${projectionEntity.title} in workspace grid tab`}
                                >
                                    {m.text}
                                </div>
                            ) : (
                                <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{m.text}</div>
                            ))}

                            {/* Interactive Entity Links: When 1 to 3 records, display sleek inline links */}
                            {!projectionEntity && singleEntities.length > 0 && (
                                <div style={{ marginTop: '6px', display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
                                    {singleEntities.map((ent, entIdx) => (
                                        <button
                                            key={entIdx}
                                            onClick={() => handleOpenEntityInWorkspace(ent)}
                                            style={{
                                                background: 'none',
                                                border: 'none',
                                                padding: 0,
                                                color: 'var(--accent, #1d4ed8)',
                                                fontSize: 'var(--font-size-sm, 0.75rem)',
                                                fontWeight: 600,
                                                cursor: 'pointer',
                                                display: 'inline-flex',
                                                alignItems: 'center',
                                                gap: '4px',
                                                textDecoration: 'underline'
                                            }}
                                            title={`Open ${ent.title} in workspace tab`}
                                        >
                                            <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
                                                <polyline points="14 2 14 8 20 8" />
                                                <line x1="16" y1="13" x2="8" y2="13" />
                                                <line x1="16" y1="17" x2="8" y2="17" />
                                            </svg>
                                            <span>{ent.title}</span>
                                            <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                                <line x1="7" y1="17" x2="17" y2="7" />
                                                <polyline points="7 7 17 7 17 17" />
                                            </svg>
                                        </button>
                                    ))}
                                </div>
                            )}

                            {m.meta && (
                                <div style={{
                                    fontSize: '0.625rem',
                                    color: m.role === 'user' ? 'var(--accent-border, #bfdbfe)' : 'var(--text-muted, #94a3b8)',
                                    marginTop: '4px',
                                    textAlign: 'right'
                                }}>
                                    {m.meta}
                                </div>
                            )}
                        </>
                    );

                    if (m.role === 'user') {
                        return (
                            <div
                                key={i}
                                className="chat-bubble chat-bubble-user"
                                style={{ maxWidth: isFullscreen ? '75%' : '90%' }}
                            >
                                {bubbleContent}
                            </div>
                        );
                    }

                    return (
                    <div
                        key={i}
                        style={{
                            alignSelf: 'flex-start',
                            maxWidth: isFullscreen ? '75%' : '90%',
                            display: 'flex',
                            flexDirection: 'column',
                            gap: '4px'
                        }}
                    >
                        {showTaskHeader && (
                            <details style={{
                                fontSize: 'calc(var(--font-size-md, 0.8125rem) * 0.7)',
                                color: m.isStreaming ? 'var(--accent)' : 'var(--text-muted)',
                                lineHeight: 1.4
                            }}>
                                <summary style={{
                                    display: 'list-item',
                                    cursor: 'pointer',
                                    userSelect: 'none',
                                    whiteSpace: 'nowrap',
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    outline: 'none'
                                }}>
                                    {lastTaskBullet}{!m.isStreaming && m.durationMs > 0 ? ` (${m.durationMs}ms)` : ''}
                                </summary>
                                <div style={{
                                    borderLeft: '1.5px solid var(--border-color)',
                                    paddingLeft: '8px',
                                    marginLeft: '3px',
                                    marginTop: '3px',
                                    display: 'flex',
                                    flexDirection: 'column',
                                    gap: '2px',
                                    color: 'var(--text-muted)'
                                }}>
                                    {taskBullets.length > 0 ? (
                                        taskBullets.map((b, bIdx) => (
                                            <div key={bIdx}>Step {bIdx + 1}: {b.text}{formatStepStats(b.totalTokens, b.durationMs)}</div>
                                        ))
                                    ) : (
                                        <div>Step 1: Thinking...</div>
                                    )}
                                    {!m.isStreaming && (m.totalTokens > 0 || m.durationMs > 0 || m.model) && (
                                        <div style={{ marginTop: '2px', opacity: 0.85 }}>
                                            {m.totalTokens || m.metrics?.total_tokens || 0} tok{m.metrics?.input_tokens ? ` (${m.metrics.input_tokens}/${m.metrics.output_tokens || 0})` : ''} • {m.durationMs || 0}ms • {m.model || 'Server Agent'}
                                        </div>
                                    )}
                                </div>
                            </details>
                        )}
                        {showBotBubble && (
                            <div className="chat-bubble chat-bubble-bot">
                                {bubbleContent}
                            </div>
                        )}
                    </div>
                    );
                })}
                <div ref={messagesEndRef} />
            </div>

            {/* Input Form Footer */}
            <div className="chat-footer-bar">
                {attachedImage && (
                    <div className="attached-image-card">
                        <img src={attachedImage.dataUrl} alt="Attached scan" className="attached-image-thumbnail" />
                        <div style={{ display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
                            <span style={{ fontWeight: 600, textOverflow: 'ellipsis', overflow: 'hidden', whiteSpace: 'nowrap' }}>
                                {attachedImage.fileName || 'Scanned Document / Photo'}
                            </span>
                            <span style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', color: 'var(--text-muted)' }}>
                                {attachedImage.fileSize ? `${Math.round(attachedImage.fileSize / 1024)} KB` : 'Camera capture'}
                            </span>
                        </div>
                        <button
                            type="button"
                            className="attached-image-remove"
                            onClick={() => setAttachedImage(null)}
                            title="Remove attachment"
                            aria-label="Remove attachment"
                        >
                            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
                                <line x1="18" y1="6" x2="6" y2="18" />
                                <line x1="6" y1="6" x2="18" y2="18" />
                            </svg>
                        </button>
                    </div>
                )}

                <form
                    onSubmit={handleSend}
                    style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: '8px'
                    }}
                >
                    {/* Camera / Document Scanner Button */}
                    <button
                        type="button"
                        className="camera-btn"
                        onClick={() => setCameraModalOpen(true)}
                        title="Scan document or capture photo via camera"
                        aria-label="Scan document with camera"
                        disabled={loading}
                    >
                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M23 19a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4l2-3h6l2 3h4a2 2 0 0 1 2 2z" />
                            <circle cx="12" cy="13" r="4" />
                        </svg>
                    </button>

                    {/* Microphone / Voice Recognition Button */}
                    <button
                        type="button"
                        className={`mic-btn ${isListening ? 'listening' : ''}`}
                        onClick={handleVoiceToggle}
                        title={isListening ? 'Stop listening' : 'Speak query via microphone'}
                        aria-label={isListening ? 'Stop listening' : 'Speak query via microphone'}
                        disabled={loading}
                    >
                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M12 1a3 3 0 0 0-3 3v8a3 3 0 0 0 6 0V4a3 3 0 0 0-3-3z" />
                            <path d="M19 10v2a7 7 0 0 1-14 0v-2" />
                            <line x1="12" y1="19" x2="12" y2="23" />
                            <line x1="8" y1="23" x2="16" y2="23" />
                        </svg>
                    </button>

                    <input
                        type="text"
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                        placeholder={isListening ? 'Listening... speak now...' : t('chat.inputPlaceholder')}
                        disabled={loading}
                        className="chat-input-field"
                        style={{
                            background: isListening ? 'var(--warning-bg, #fef3c7)' : undefined,
                            borderColor: isListening ? 'var(--warning, #d97706)' : undefined
                        }}
                    />

                    {/* Send Button with localized hover tooltip */}
                    <div className="chat-send-wrapper">
                        <button
                            type="submit"
                            className="chat-send-btn"
                            disabled={loading || (!query.trim() && !attachedImage)}
                            title={t('chat.send')}
                            aria-label={t('chat.send')}
                        >
                            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                <line x1="22" y1="2" x2="11" y2="13" />
                                <polygon points="22 2 15 22 11 13 2 9 22 2" fill="currentColor" fillOpacity="0.2" />
                            </svg>
                        </button>
                        <span className="chat-send-tooltip">{t('chat.send')}</span>
                    </div>
                </form>
            </div>

            {/* Live Camera Scanner Viewfinder Modal */}
            <CameraScanModal
                isOpen={cameraModalOpen}
                onClose={() => setCameraModalOpen(false)}
                onCapture={(photo) => setAttachedImage(photo)}
            />
        </aside>
    );
}
