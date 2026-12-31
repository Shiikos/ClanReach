// 「开始新一轮」去客户页选人时，把填到一半的内容和勾选存在这个标签页里。
// 只有网址里带着同一个编号（/campaigns/new?draft=、/customers?pick=）才会用，平时打开这两页不受影响。
window.RoundDraft = (function () {
    const DRAFT = 'round-draft', PICK = 'round-pick';
    function read(key, id) {
        try { const d = JSON.parse(sessionStorage.getItem(key) || 'null'); return d && id && d.id === id ? d : null; } catch (e) { return null; }
    }
    function write(key, d) { sessionStorage.setItem(key, JSON.stringify(d)); }
    function wizardURL(id, ids) { return '/campaigns/new?draft=' + encodeURIComponent(id) + (ids && ids.length ? '&account_ids=' + ids.join(',') : ''); }
    return {
        get: (id) => read(DRAFT, id),
        picked: (id) => { const p = read(PICK, id); return p ? p.ids : []; },
        setPicked: (id, ids) => write(PICK, { id, ids }),
        // 存不下（比如信里贴了很大的图）会抛错，由调用的地方提示，不能跳走。
        save: (d) => { write(DRAFT, d); write(PICK, { id: d.id, ids: d.accountIds }); },
        clear: () => { try { sessionStorage.removeItem(DRAFT); sessionStorage.removeItem(PICK); } catch (e) { /* 没存过 */ } },
        newID: () => Date.now().toString(36) + Math.random().toString(36).slice(2, 8),
        wizardURL,
    };
})();
