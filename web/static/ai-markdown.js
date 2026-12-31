// AI 返回的内容不可信（可能被网页里的文字诱导输出 <script> 或 onerror=），
// 别人存的模板、活动和导入的邮件也一样。先用 DOMPurify 去掉脚本和事件属性，再放进页面。
// 注意要清洗字符串：先塞进元素再清洗，哪怕元素没挂到页面上，onerror 也会执行。
function canSanitize() { return !!window.DOMPurify && DOMPurify.isSupported; }

// 保留的 target 可能被用来操纵原页面，统一配上 rel（和编辑器自己加的一样）。
if (canSanitize()) DOMPurify.addHook('afterSanitizeAttributes', function (el) {
    if (el.hasAttribute('target')) el.setAttribute('rel', 'noopener noreferrer');
});

function sanitizeHTML(html) {
    if (canSanitize()) {
        // target 是链接要的；contenteditable 是编辑器的列表标记和预览里可改的开头要的。
        return DOMPurify.sanitize(html || '', { USE_PROFILES: { html: true }, ADD_ATTR: ['target', 'contenteditable'] });
    }
    // 净化库没加载成功时退回纯文本，宁可难看也不执行脚本。
    const div = document.createElement('div');
    div.textContent = html || '';
    return div.innerHTML;
}

function renderAIMarkdown(markdown, container) {
    const el = typeof container === 'string' ? document.getElementById(container) : container;
    if (!el) return;
    marked.setOptions({ gfm: true, breaks: true });
    el.innerHTML = sanitizeHTML(marked.parse(markdown || ''));
    el.classList.add('ai-markdown');
}

// escText 把任意文字转成可以安全拼进 HTML 的形式。
function escText(s) {
    return String(s == null ? '' : s)
        .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}
