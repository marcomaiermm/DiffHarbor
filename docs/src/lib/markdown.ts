/** Splits Markdown into fenced code blocks and what is between them. */
export function split(markdown: string): { code: boolean; text: string }[] {
	return markdown
		.split(/^((`{3,})[^\n]*\n[\s\S]*?^\2[ \t]*$)/m)
		.flatMap((text, i) => (i % 3 === 2 ? [] : [{ code: i % 3 === 1, text }]));
}

const attribute = (tag: string, name: string) => tag.match(new RegExp(`${name}="([^"]*)"`))?.[1];

/**
 * A page's source as plain Markdown: components written out, links to other
 * pages leading to their Markdown. An unknown component is an error.
 */
export function plain(id: string, title: string, body: string, site: string): string {
	const text = split(body)
		.map(({ code, text }) => {
			if (code) return text;
			const out = text
				.replace(/^import .*;\n/gm, '')
				.replace(/^<!--.*?-->\n/gm, '')
				.replace(/^<TabItem ([^>]*)>$/gm, (_, tag) => `**${attribute(tag, 'label')}:**`)
				.replace(/^<\/?(Tabs|TabItem)( [^>]*)?>$/gm, '')
				.replace(/\]\((\/[^)#\s]*?)\/?(#[^)\s]*)?\)/g, (_, path, hash = '') =>
					/\.\w+$/.test(path) ? `](${site}${path}${hash})` : `](${site}${path}.md${hash})`
				);
			// Inline code and escaped brackets may look like tags.
			const tag = out.replace(/(`+)[\s\S]*?\1/g, '').match(/(?<!\\)<\/?[A-Za-z][^>]*>/);
			if (tag) throw new Error(`${id}: ${tag[0]} has no Markdown form, see src/lib/markdown.ts`);
			return out;
		})
		.join('');
	return `# ${title}\n\n${text.replace(/\n{3,}/g, '\n\n').trim()}\n`;
}
