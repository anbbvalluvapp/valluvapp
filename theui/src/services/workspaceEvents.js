/**
 * Workspace Event Bus for decoupling Chat and Dashboard from Workspace tab orchestration.
 */

const OPEN_ENTITY_TAB_EVENT = 'vapp:open-entity-tab';

export function emitOpenEntityTab(tabSpec) {
    if (!tabSpec) return;
    const event = new CustomEvent(OPEN_ENTITY_TAB_EVENT, {
        detail: tabSpec,
        bubbles: true
    });
    window.dispatchEvent(event);
}

export function onOpenEntityTab(handler) {
    const listener = (e) => {
        if (e.detail) {
            handler(e.detail);
        }
    };
    window.addEventListener(OPEN_ENTITY_TAB_EVENT, listener);
    return () => window.removeEventListener(OPEN_ENTITY_TAB_EVENT, listener);
}
