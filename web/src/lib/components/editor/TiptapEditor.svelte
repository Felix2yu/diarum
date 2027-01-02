<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { SvelteMap } from 'svelte/reactivity';
  import { renderMarkdown } from '#lib/utils/renderMarkdown.js';
  import MediaPicker from '#lib/components/editor/MediaPicker.svelte';
  import TouchToolbar, {
    type TouchToolbarAction
  } from '#lib/components/editor/TouchToolbar.svelte';
  import UploadQueuePanel from '#lib/components/editor/UploadQueuePanel.svelte';
  import { isCheveretoResult } from '#lib/utils/uploadImage.js';
  import { getMediaFileUrl } from '#lib/api/media.js';
  import type { MediaWithDiary } from '#lib/api/media.js';
  import { UploadQueue, createUploadJobId, type UploadJob } from '#lib/utils/uploadQueue.js';
  import { openLightbox, openMediaDetails } from '#lib/stores/lightbox.js';
  import { mediaAuth } from '#lib/utils/mediaAuth.js';

  let {
    content = $bindable(''),
    onChange = (value: string) => {},
    placeholder = '开始书写...',
    selectedContent = $bindable(''),
    emptyStatePrompt = '',
    onFocusChange = (focused: boolean) => {}
  } = $props();

  let textareaEl = $state<HTMLTextAreaElement | null>(null);
  let isFocused = $state(false);
  let uploadError = $state('');
  let uploadJobs = $state<UploadJob[]>([]);
  let showMediaPicker = $state(false);
  let isDraggingFiles = $state(false);
  let isTouchDevice = $state(false);

  let fileInput = $state<HTMLInputElement | null>(null);

  // 触屏且正在编辑时，工具栏贴键盘上方显示，替代左下角的悬浮按钮
  let showTouchToolbar = $derived(isTouchDevice && isFocused && !showMediaPicker);

  const uploadQueue = new UploadQueue({
    concurrency: 3,
    onUpdate: (jobs) => {
      uploadJobs = jobs;
    }
  });
  const placeholders = new SvelteMap<string, string>();

  onDestroy(() => uploadQueue.destroy());

  onMount(() => {
    isTouchDevice = window.matchMedia('(pointer: coarse)').matches || navigator.maxTouchPoints > 0;
  });

  function handleInput(e: Event) {
    const ta = e.target as HTMLTextAreaElement;
    const val = ta.value;
    content = val;
    onChange(val);
  }

  function handleFocus() {
    isFocused = true;
    onFocusChange(true);
  }

  function handleBlur() {
    isFocused = false;
    onFocusChange(false);
  }

  function updateSelectedText() {
    if (!textareaEl) {
      selectedContent = '';
      return;
    }
    const start = textareaEl.selectionStart ?? 0;
    const end = textareaEl.selectionEnd ?? 0;
    if (start === end) {
      selectedContent = '';
      return;
    }
    selectedContent = textareaEl.value.substring(start, end);
  }

  function handlePreviewClick(event: MouseEvent) {
    const image = (event.target as HTMLElement).closest('img');
    if (image) {
      event.preventDefault();
      event.stopPropagation();
      openLightbox({ src: image.currentSrc || image.src, alt: image.alt });
      return;
    }
    if (!textareaEl) return;
    textareaEl.focus();
    const len = textareaEl.value.length;
    try {
      textareaEl.setSelectionRange(len, len);
    } catch (e) {
      // ignore
    }
  }

  function escapeRegExp(value: string): string {
    return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  /** 从正文中移除地址为 ref 的图片（Markdown 图片或内联 HTML img）。 */
  function removeImageFromMarkdown(markdown: string, ref: string): string {
    const esc = escapeRegExp(ref);
    const markdownImage = new RegExp(`!\\[[^\\]]*\\]\\(\\s*<?${esc}>?(?:\\s+"[^"]*")?\\s*\\)`, 'g');
    const htmlImage = new RegExp(`<img\\b[^>]*\\bsrc\\s*=\\s*["']${esc}["'][^>]*>`, 'gi');
    return markdown.replace(markdownImage, '').replace(htmlImage, '');
  }

  /** 详情面板的"从正文移除"：按地址把图片从日记正文里删掉。 */
  function removeFromEntry(ref: string) {
    const current = content ?? '';
    const next = removeImageFromMarkdown(current, ref);
    if (next === current) return;
    content = next;
    onChange(next);
  }

  const INFO_ICON =
    '<svg width="16" height="16" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path stroke-linecap="round" d="M12 11v5M12 8h.01" /></svg>';

  /**
   * 预览里悬停图片时浮出"图片详情"按钮（data:/blob: 等不可管理的地址除外），
   * 点击打开带图库详情的灯箱。预览 DOM 由 {@html} 重建，按钮随图片增删。
   */
  function imageInfoButtons(node: HTMLElement) {
    let button: HTMLButtonElement | null = null;
    let shownFor: HTMLImageElement | null = null;

    function hide() {
      button?.remove();
      button = null;
      shownFor = null;
    }

    function position(img: HTMLImageElement) {
      if (!button) return;
      const nodeRect = node.getBoundingClientRect();
      const imgRect = img.getBoundingClientRect();
      button.style.top = `${imgRect.top - nodeRect.top + node.scrollTop + 8}px`;
      button.style.left = `${imgRect.left - nodeRect.left + imgRect.width - button.offsetWidth - 8}px`;
    }

    function show(img: HTMLImageElement) {
      if (shownFor === img && button) {
        position(img);
        return;
      }
      hide();
      const src = img.getAttribute('src') || '';
      if (!src || /^(data|blob|uploading):/i.test(src) || img.dataset.uploading === 'true') return;
      const el = document.createElement('button');
      el.type = 'button';
      el.className = 'image-info-btn';
      el.title = '图片详情';
      el.setAttribute('aria-label', '图片详情');
      el.innerHTML = INFO_ICON;
      el.addEventListener('click', (event) => {
        event.preventDefault();
        event.stopPropagation();
        openMediaDetails(img, node, removeFromEntry);
      });
      node.appendChild(el);
      button = el;
      shownFor = img;
      position(img);
    }

    function handleMouseOver(event: MouseEvent) {
      const target = event.target;
      if (!(target instanceof Element)) return;
      if (button && (target === button || button.contains(target))) return;
      const img = target.closest('img');
      if (img instanceof HTMLImageElement && node.contains(img)) {
        show(img);
      } else {
        hide();
      }
    }

    // {@html} 重建后旧图片脱离文档，按钮一起收起，悬停时再出现。
    const observer = new MutationObserver(() => {
      if (shownFor && !node.contains(shownFor)) hide();
    });
    observer.observe(node, { childList: true, subtree: true });
    node.addEventListener('mouseover', handleMouseOver);
    node.addEventListener('mouseleave', hide);

    return {
      destroy() {
        observer.disconnect();
        node.removeEventListener('mouseover', handleMouseOver);
        node.removeEventListener('mouseleave', hide);
        hide();
      }
    };
  }

  function insertTextAtCursor(textToInsert: string, cursorOffset: number = 0) {
    if (!textareaEl) {
      content = (content ?? '') + textToInsert;
      onChange(content);
      return;
    }

    const start = textareaEl.selectionStart ?? content.length;
    const end = textareaEl.selectionEnd ?? content.length;
    const currentValue = textareaEl.value;

    const newValue = currentValue.substring(0, start) + textToInsert + currentValue.substring(end);

    textareaEl.value = newValue;
    content = newValue;
    onChange(newValue);

    const newCursor = start + textToInsert.length + cursorOffset;
    requestAnimationFrame(() => {
      if (textareaEl) {
        textareaEl.focus();
        try {
          textareaEl.setSelectionRange(newCursor, newCursor);
        } catch (e) {
          // ignore
        }
      }
    });
  }

  /** 用新文本替换 [start, end) 区间，并在下一帧恢复焦点与选区 */
  function replaceRange(
    start: number,
    end: number,
    text: string,
    selStart: number,
    selEnd: number
  ) {
    if (!textareaEl) return;
    const value = content ?? '';
    const next = value.slice(0, start) + text + value.slice(end);
    textareaEl.value = next;
    content = next;
    onChange(next);
    requestAnimationFrame(() => {
      if (!textareaEl) return;
      textareaEl.focus();
      try {
        textareaEl.setSelectionRange(selStart, selEnd);
      } catch {
        // ignore
      }
    });
  }

  /** 行内格式：无选区时插入成对标记并把光标放在中间，有选区时包裹选中文本 */
  function applyInlineFormat(marker: string) {
    const value = content ?? '';
    const start = textareaEl?.selectionStart ?? value.length;
    const end = textareaEl?.selectionEnd ?? start;
    const selected = value.slice(start, end);
    if (selected) {
      replaceRange(
        start,
        end,
        `${marker}${selected}${marker}`,
        start + marker.length,
        start + marker.length + selected.length
      );
      return;
    }
    replaceRange(start, end, `${marker}${marker}`, start + marker.length, start + marker.length);
  }

  /** 行首前缀（标题/列表/引用）：选区覆盖的所有非空行统一切换前缀 */
  function toggleLinePrefix(prefix: string) {
    const value = content ?? '';
    const start = textareaEl?.selectionStart ?? value.length;
    const end = textareaEl?.selectionEnd ?? start;
    const lineStart = value.lastIndexOf('\n', start - 1) + 1;
    const nextBreak = value.indexOf('\n', end);
    const lineEnd = nextBreak === -1 ? value.length : nextBreak;
    const block = value.slice(lineStart, lineEnd);
    const lines = block.split('\n');
    const nonEmpty = lines.filter((line) => line.trim() !== '');
    if (nonEmpty.length === 0) {
      const insertion = `${prefix} `;
      replaceRange(start, end, insertion, start + insertion.length, start + insertion.length);
      return;
    }
    const allPrefixed = nonEmpty.every((line) => line.startsWith(`${prefix} `));
    const updated = lines
      .map((line) => {
        if (line.trim() === '') return line;
        return allPrefixed ? line.slice(prefix.length + 1) : `${prefix} ${line}`;
      })
      .join('\n');
    const delta = updated.length - block.length;
    const maxPos = lineStart + updated.length;
    const nextStart = Math.max(lineStart, Math.min(maxPos, start + delta));
    const nextEnd = Math.max(nextStart, Math.min(maxPos, end + delta));
    replaceRange(lineStart, lineEnd, updated, nextStart, nextEnd);
  }

  function handleTouchAction(action: TouchToolbarAction) {
    switch (action) {
      case 'bold':
        applyInlineFormat('**');
        break;
      case 'italic':
        applyInlineFormat('*');
        break;
      case 'heading':
        toggleLinePrefix('##');
        break;
      case 'list':
        toggleLinePrefix('-');
        break;
      case 'quote':
        toggleLinePrefix('>');
        break;
      case 'divider':
        insertTextAtCursor('\n---\n');
        break;
      case 'upload':
        triggerFileSelect();
        break;
      case 'gallery':
        triggerMediaPicker();
        break;
    }
  }

  function triggerFileSelect() {
    uploadError = '';
    if (fileInput) {
      fileInput.value = '';
      fileInput.click();
    }
  }

  function triggerMediaPicker() {
    uploadError = '';
    showMediaPicker = true;
  }

  async function handleFileSelect(e: Event) {
    const input = e.target as HTMLInputElement;
    enqueueFiles(Array.from(input.files ?? []));
    input.value = '';
  }

  /**
   * 把图片加入上传队列：先插入占位符，再按队列并发上传。
   * 供文件选择、拖拽与粘贴三条入口复用。
   */
  function enqueueFiles(files: File[]) {
    if (files.length === 0) return;

    uploadError = '';
    const validFiles: File[] = [];
    const errors: string[] = [];
    for (const file of files) {
      const error = validateUploadFile(file);
      if (error) {
        errors.push(`${file.name}：${error}`);
      } else {
        validFiles.push(file);
      }
    }
    if (errors.length > 0) {
      uploadError = errors.slice(0, 2).join('；');
    }
    if (validFiles.length === 0) return;

    const prepared = validFiles.map((file) => {
      const id = createUploadJobId();
      const token = `![上传中：${file.name}](uploading:${id})`;
      placeholders.set(id, token);
      return { file, id, token };
    });

    insertTextAtCursor(`\n${prepared.map((item) => item.token).join('\n')}\n`);

    for (const item of prepared) {
      uploadQueue.enqueue(
        item.file,
        {},
        {
          onSuccess: handleUploadSuccess,
          onError: handleUploadError,
          onCancel: handleUploadCancel
        },
        item.id
      );
    }
  }

  // 粘贴截图：直接进入上传队列，避免粘贴成文件名或 base64
  function handlePaste(event: ClipboardEvent) {
    const clipboard = event.clipboardData;
    if (!clipboard) return;
    const files = Array.from(clipboard.items)
      .filter((item) => item.kind === 'file' && item.type.startsWith('image/'))
      .map((item) => item.getAsFile())
      .filter((file): file is File => file !== null);
    if (files.length === 0) return;
    event.preventDefault();
    enqueueFiles(files);
  }

  function handleDragOver(event: DragEvent) {
    if (!event.dataTransfer) return;
    const hasFiles = Array.from(event.dataTransfer.types ?? []).includes('Files');
    if (!hasFiles) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = 'copy';
    isDraggingFiles = true;
  }

  function handleDragLeave(event: DragEvent) {
    const current = event.currentTarget as HTMLElement | null;
    const related = event.relatedTarget as Node | null;
    if (current && related && current.contains(related)) return;
    isDraggingFiles = false;
  }

  function handleDrop(event: DragEvent) {
    event.preventDefault();
    isDraggingFiles = false;
    const files = Array.from(event.dataTransfer?.files ?? []);
    enqueueFiles(files);
  }

  function validateUploadFile(file: File): string | null {
    const allowedTypes = ['image/jpeg', 'image/png', 'image/gif', 'image/webp', 'image/svg+xml'];
    if (!allowedTypes.includes(file.type)) {
      return '不支持的图片格式';
    }
    if (file.size > 50 * 1024 * 1024) {
      return '文件超过 50MB';
    }
    return null;
  }

  function fileNameWithoutExtension(name: string): string {
    return name.replace(/\.[^/.]+$/, '');
  }

  function replaceToken(token: string, replacement: string) {
    const current = textareaEl?.value ?? content ?? '';
    const index = current.indexOf(token);
    if (index === -1) {
      if (replacement) {
        insertTextAtCursor(`\n${replacement}\n`);
      }
      return;
    }

    const newValue = current.slice(0, index) + replacement + current.slice(index + token.length);
    const cursor = textareaEl?.selectionStart ?? newValue.length;
    const delta = replacement.length - token.length;

    if (textareaEl) {
      textareaEl.value = newValue;
    }
    content = newValue;
    onChange(newValue);

    requestAnimationFrame(() => {
      if (!textareaEl) return;
      const next = cursor > index ? Math.max(0, cursor + delta) : cursor;
      try {
        textareaEl.setSelectionRange(next, next);
      } catch {
        // ignore
      }
    });
  }

  function handleUploadSuccess(job: UploadJob) {
    const token = placeholders.get(job.id);
    if (!token || !job.result) return;

    let imageUrl = '';
    let altText = fileNameWithoutExtension(job.file.name);

    if (isCheveretoResult(job.result)) {
      imageUrl = job.result.cheveretoUrl;
    } else {
      imageUrl = getMediaFileUrl(job.result);
      if (job.result.name) {
        altText = fileNameWithoutExtension(job.result.name);
      }
    }

    if (!imageUrl) return;
    replaceToken(token, `![${altText}](${imageUrl})`);
    placeholders.delete(job.id);
    setTimeout(() => uploadQueue.remove(job.id), 1800);
  }

  function handleUploadError(job: UploadJob) {
    const token = placeholders.get(job.id);
    if (!token) return;
    const failedToken = `![上传失败：${job.file.name}](uploading:${job.id})`;
    replaceToken(token, failedToken);
    placeholders.set(job.id, failedToken);
  }

  function handleUploadCancel(job: UploadJob) {
    const token = placeholders.get(job.id);
    if (token) {
      replaceToken(token, '');
    }
    placeholders.delete(job.id);
  }

  function cancelUpload(id: string) {
    uploadQueue.cancel(id);
  }

  function retryUpload(id: string) {
    uploadQueue.retry(id);
  }

  function removeUpload(id: string) {
    const token = placeholders.get(id);
    if (token) {
      replaceToken(token, '');
    }
    placeholders.delete(id);
    uploadQueue.remove(id);
  }

  function clearFinishedUploads() {
    for (const job of uploadJobs) {
      if (job.status === 'uploading' || job.status === 'queued') continue;
      const token = placeholders.get(job.id);
      if (token) {
        replaceToken(token, '');
      }
      placeholders.delete(job.id);
    }
    uploadQueue.clearFinished();
  }

  function handleMediaSelect(media: MediaWithDiary) {
    const imageUrl = getMediaFileUrl(media);
    const altText = media.alt || media.name || '图片';
    const markdown = `\n![${altText}](${imageUrl})\n`;
    insertTextAtCursor(markdown);
    showMediaPicker = false;
  }

  function handleMediaPickerClose() {
    showMediaPicker = false;
  }

  $effect(() => {
    const cur = content;
    if (textareaEl && textareaEl.value !== cur) {
      if (!isFocused) {
        textareaEl.value = cur;
      } else {
        const len = textareaEl.value.length;
        if (cur === '' || Math.abs(len - cur.length) > 100) {
          const pos = textareaEl.selectionStart ?? len;
          textareaEl.value = cur;
          const newPos = Math.min(pos, cur.length);
          try {
            textareaEl.setSelectionRange(newPos, newPos);
          } catch (e) {
            // ignore
          }
        }
      }
    }
  });
</script>

<!-- eslint-disable svelte/no-at-html-tags -->
<!-- 本文件所有 {@html} 出口均已过 DOMPurify 净化 -->

<div
  class="markdown-editor"
  class:has-touch-toolbar={showTouchToolbar}
  role="presentation"
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
>
  <input
    type="file"
    bind:this={fileInput}
    accept="image/jpeg,image/png,image/gif,image/webp,image/svg+xml"
    multiple
    onchange={handleFileSelect}
    class="hidden-file-input"
  />

  <textarea
    bind:this={textareaEl}
    class="markdown-textarea {isFocused ? 'is-focused' : 'is-blurred'}"
    {placeholder}
    oninput={handleInput}
    onpaste={handlePaste}
    onfocus={handleFocus}
    onblur={handleBlur}
    onselect={updateSelectedText}
    onclick={updateSelectedText}
    spellcheck="false"></textarea>

  {#if isDraggingFiles}
    <div
      class="pointer-events-none absolute inset-0 z-30 flex items-center justify-center rounded-xl border-2 border-dashed border-primary/70 bg-primary/10 backdrop-blur-[1px]"
    >
      <span class="rounded-lg bg-card/95 px-3 py-2 text-sm font-medium text-foreground shadow">
        松开以上传图片
      </span>
    </div>
  {/if}

  {#if !isFocused && content}
    <div class="markdown-preview" use:mediaAuth use:imageInfoButtons onclick={handlePreviewClick}>
      {@html renderMarkdown(content)}
    </div>
  {:else if !isFocused && !content && emptyStatePrompt}
    <button
      type="button"
      class="empty-state-overlay"
      onclick={handlePreviewClick}
      aria-label="编辑器焦点"
    >
      <div class="text-center text-muted-foreground">
        <p class="text-sm">{emptyStatePrompt}</p>
      </div>
    </button>
  {/if}

  <!-- 左下角：图片上传 + 媒体库（与右下角语音按钮风格一致） -->
  <div class="absolute bottom-3 left-3 z-10 flex items-center gap-2">
    {#if uploadError}
      <div
        class="bg-destructive/90 text-destructive-foreground rounded-lg px-3 py-1.5 text-xs shadow-md"
      >
        {uploadError}
      </div>
    {/if}
    {#if !showTouchToolbar}
      <button
        type="button"
        onclick={triggerFileSelect}
        title="上传图片（可多选）"
        class="inline-flex items-center gap-2 rounded-full bg-primary/90 px-3 py-2 text-sm font-medium text-primary-foreground shadow-lg shadow-primary/20 transition-all hover:bg-primary"
      >
        <svg
          class="h-4 w-4"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z"
          />
        </svg>
        <span class="hidden sm:inline">上传图片</span>
      </button>
      <button
        type="button"
        onclick={triggerMediaPicker}
        title="从媒体库选择"
        class="inline-flex items-center gap-2 rounded-full bg-muted/80 px-3 py-2 text-sm font-medium text-foreground shadow-lg transition-all hover:bg-muted"
      >
        <svg
          class="h-4 w-4"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10"
          />
        </svg>
        <span class="hidden sm:inline">媒体库</span>
      </button>
    {/if}
  </div>

  <UploadQueuePanel
    jobs={uploadJobs}
    onCancel={cancelUpload}
    onRetry={retryUpload}
    onRemove={removeUpload}
    onClear={clearFinishedUploads}
  />

  {#if showMediaPicker}
    <MediaPicker onSelect={handleMediaSelect} onClose={handleMediaPickerClose} />
  {/if}

  <TouchToolbar visible={showTouchToolbar} onaction={handleTouchAction} />
</div>

<!-- eslint-enable svelte/no-at-html-tags -->
<style>
  .markdown-editor {
    position: relative;
    width: 100%;
    flex: 1 1 auto;
    height: 100%;
    min-height: 500px;
    display: flex;
    flex-direction: column;
  }

  .hidden-file-input {
    display: none;
  }

  .markdown-textarea {
    display: block;
    width: 100%;
    flex: 1 1 auto;
    min-height: 500px;
    padding: 1.5rem 1.75rem;
    padding-bottom: 3.5rem;
    border: none;
    border-radius: 0.75rem;
    background: transparent;
    color: hsl(var(--foreground) / 0.92);
    font-size: 1rem;
    line-height: 1.8;
    font-family:
      ui-sans-serif,
      system-ui,
      -apple-system,
      'Segoe UI',
      sans-serif;
    outline: none;
    resize: none;
    white-space: pre-wrap;
    word-break: break-word;
    tab-size: 2;
    box-sizing: border-box;
    transition: opacity 0.15s ease;
  }

  .markdown-textarea.is-blurred {
    opacity: 0;
    pointer-events: none;
  }

  .markdown-textarea.is-focused {
    opacity: 1;
  }

  /* 触屏工具栏出现时给正文底部留白，保证最后几行能滚到工具栏上方 */
  .markdown-editor.has-touch-toolbar .markdown-textarea {
    padding-bottom: 7rem;
  }

  .markdown-preview {
    position: absolute;
    inset: 0;
    padding: 1.5rem 1.75rem;
    padding-bottom: 3.5rem;
    overflow-y: auto;
    cursor: text;
    color: hsl(var(--foreground) / 0.92);
    line-height: 1.8;
    font-size: 1rem;
    box-sizing: border-box;
  }

  .markdown-preview :global(> *:first-child) {
    margin-top: 0;
  }

  .markdown-preview :global(> *:last-child) {
    margin-bottom: 0;
  }

  .markdown-preview :global(p) {
    margin: 0 0 0.9rem;
  }

  /* 单个换行符（<br>）的高度，介于同一段落和新段落之间 */
  .markdown-preview :global(br) {
    display: block;
    content: '';
    margin-top: 0.45rem;
  }

  .markdown-preview :global(h1) {
    font-size: 1.65rem;
    font-weight: 600;
    margin: 1.8rem 0 0.9rem;
    padding-bottom: 0.35rem;
    border-bottom: 1px solid hsl(var(--border) / 0.55);
    color: hsl(var(--foreground));
  }

  .markdown-preview :global(h2) {
    font-size: 1.35rem;
    font-weight: 600;
    margin: 1.4rem 0 0.7rem;
    color: hsl(var(--foreground));
  }

  .markdown-preview :global(h3) {
    font-size: 1.15rem;
    font-weight: 600;
    margin: 1.2rem 0 0.55rem;
    color: hsl(var(--foreground));
  }

  .markdown-preview :global(h4),
  .markdown-preview :global(h5),
  .markdown-preview :global(h6) {
    font-size: 1rem;
    font-weight: 600;
    margin: 1rem 0 0.5rem;
    color: hsl(var(--foreground));
  }

  .markdown-preview :global(strong) {
    font-weight: 600;
    color: hsl(var(--foreground));
  }

  .markdown-preview :global(em) {
    font-style: italic;
  }

  .markdown-preview :global(ul),
  .markdown-preview :global(ol) {
    margin: 0.25rem 0 0.9rem;
    padding-left: 1.6rem;
  }

  .markdown-preview :global(li) {
    margin: 0.15rem 0;
  }

  .markdown-preview :global(ul li) {
    list-style: disc;
  }

  .markdown-preview :global(ol li) {
    list-style: decimal;
  }

  .markdown-preview :global(blockquote) {
    margin: 0.6rem 0 0.9rem;
    padding: 0.3rem 0.9rem;
    border-left: 3px solid hsl(var(--primary) / 0.55);
    background: hsl(var(--muted) / 0.35);
    color: hsl(var(--muted-foreground));
    border-radius: 0 0.5rem 0.5rem 0;
  }

  .markdown-preview :global(blockquote p) {
    margin: 0;
  }

  .markdown-preview :global(code) {
    padding: 0.1rem 0.38rem;
    background: hsl(var(--muted) / 0.55);
    border-radius: 0.3rem;
    font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    font-size: 0.86em;
    color: hsl(var(--foreground) / 0.92);
  }

  .markdown-preview :global(pre) {
    background: hsl(var(--muted) / 0.35);
    border: 1px solid hsl(var(--border) / 0.45);
    border-radius: 0.5rem;
    padding: 0.85rem 1rem;
    overflow-x: auto;
    margin: 0.6rem 0 0.9rem;
  }

  .markdown-preview :global(pre code) {
    background: transparent;
    border: none;
    padding: 0;
    font-size: 0.86rem;
  }

  .markdown-preview :global(hr) {
    border: none;
    border-top: 1px solid hsl(var(--border) / 0.55);
    margin: 1rem 0;
  }

  .markdown-preview :global(a) {
    color: hsl(var(--primary));
    text-decoration: none;
  }

  .markdown-preview :global(a:hover) {
    text-decoration: underline;
  }

  .markdown-preview :global(img) {
    max-width: 100%;
    height: auto;
    border-radius: 0.5rem;
    display: block;
    margin: 0.6rem auto;
    box-shadow: 0 2px 8px rgba(0, 0, 0, 0.1);
  }

  .empty-state-overlay {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 100%;
    background: transparent;
    border: 0;
    padding: 0;
    cursor: text;
  }

  /* 预览图片悬停浮出的详情按钮（由 action 动态创建，需要 global 选择器） */
  :global(.image-info-btn) {
    position: absolute;
    z-index: 10;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: 0;
    border-radius: 999px;
    background: rgb(0 0 0 / 0.55);
    color: #fff;
    cursor: pointer;
    transition: background 0.15s ease;
  }

  :global(.image-info-btn:hover) {
    background: rgb(0 0 0 / 0.8);
  }
</style>
