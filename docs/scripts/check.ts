// Checks the built site in dist/ and the pages' text. `bun run build` ends with it.
import { readFileSync } from 'node:fs';
import { Glob } from 'bun';
import { moved } from '../moved.mjs';
import { base, site } from '../site.mjs';
import { consoleCommands } from '../src/lib/console.mjs';
import { split } from '../src/lib/markdown';

/** Every link inside the site leads to a page, and to a section on it. */
export async function links(html: Record<string, string>, files: Set<string>, origin: string): Promise<string[]> {
	const ids: Record<string, Set<string>> = {};
	const found: { page: string; href: string }[] = [];
	for (const [page, text] of Object.entries(html)) {
		ids[page] = new Set(['', '_top']);
		await new HTMLRewriter()
			.on('[id]', { element: (e) => void ids[page].add(e.getAttribute('id')!) })
			.on('a[href], link[href]:not([rel=canonical])', {
				element: (e) => void found.push({ page, href: e.getAttribute('href')! }),
			})
			.on('[src]', { element: (e) => void found.push({ page, href: e.getAttribute('src')! }) })
			.transform(new Response(text))
			.text();
	}
	return found.flatMap(({ page, href }) => {
		const url = new URL(href, origin + page);
		if (url.origin !== origin) return [];
		const path = decodeURIComponent(url.pathname);
		if (!(path in html)) return files.has(path) ? [] : [`${page}: ${href} leads to no page`];
		const id = decodeURIComponent(url.hash.slice(1));
		return ids[path].has(id) ? [] : [`${page}: ${href} leads to no section`];
	});
}

const banned =
	/\b(simply|just|easy|easily|powerful|seamless(?:ly)?|blazing(?:ly)?|(?<!release-)please(?!-)|note that|unfortunately|currently)\b/i;

/** What a component shows from its attributes, each as a paragraph. */
const attributeTexts = (tag: string) =>
	[...tag.matchAll(/label="([^"]*)"/g)].map((m) => `\n\n${m[1]}\n\n`).join('');

/** The rules of STYLE.md that a script can check. */
export function wording(page: string, source: string): string[] {
	const [, front = '', body = source] = source.match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/) ?? [];
	const description = front.match(/^description: (.*)$/m)?.[1] ?? '';
	const prose = split(`${description}\n\n${body}`)
		.map(({ code, text }) => (code ? '\n\n' : text))
		.join('')
		.replace(/^import .*$/gm, '')
		.replace(/<!--[\s\S]*?-->/g, '')
		.replace(/<\w+ [^>]*>/g, attributeTexts)
		.replace(/<[^>]*>/g, '')
		.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
		.replace(/(`+)[\s\S]*?\1/g, 'CODE')
		.replace(/\*\*/g, '');
	const problems: string[] = [];
	// A list item, a table cell and a heading each stand alone.
	for (const block of prose.split(/\n{2,}|\n(?=\s*(?:[-*#|]|\d+\.)\s*)|\|/)) {
		const text = block.replace(/\s+/g, ' ').trim();
		if (/^#+ /.test(text) && text.split(' ').length > 6) problems.push(`${page}: heading over 5 words: ${text}`);
		for (const sentence of text.split(/(?<=[.!?:])\s+/)) {
			const say = (what: string) => problems.push(`${page}: ${what}: ${sentence}`);
			const words = sentence.split(' ').filter((word) => /\w/.test(word)).length;
			if (words > 30) say(`${words} words, 30 at most`);
			const word = sentence.match(banned);
			if (word) say(`"${word[0]}"`);
			if (sentence.includes('—')) say('em dash');
			if (sentence.includes('!')) say('exclamation mark');
			if (/\b[dD]iffharbor\b/.test(sentence)) say('the product is "DiffHarbor", the command `diffharbor`');
		}
	}
	return problems;
}

/** Splits a shell script into its simple commands. Knows quotes, comments, heredocs and pipes. */
export function shell(script: string): string[][] {
	const commands: string[][] = [[]];
	let word: string | undefined;
	const end = () => {
		if (word !== undefined) commands.at(-1)!.push(word);
		word = undefined;
	};
	const source = script
		.replace(/\\\n/g, ' ')
		.replace(/(<<-?\s*(['"]?)(\w+)\2[^\n]*\n)[\s\S]*?^\s*\3$/gm, '$1');
	for (const [token] of source.matchAll(/'[^']*'|"(?:\\.|[^"\\])*"|\\.|(?<=^|\s)#[^\n]*|[|;&()\n]|\s|[^\s'"\\|;&()]+/g)) {
		if (/^[|;&()\n]$/.test(token)) {
			end();
			commands.push([]);
		} else if (/^\s$/.test(token)) end();
		else if (!token.startsWith('#') || word !== undefined) word = (word ?? '') + token.replace(/^(['"])([\s\S]*)\1$/, '$2');
	}
	end();
	return commands.filter((words) => words.length);
}

/** The commands of the program and their options, read from its source. */
export function program(source: string): Map<string, Set<string>> {
	const commands = new Map<string, Set<string>>();
	for (const [, name] of source.matchAll(/os\.Args\[1\] == "(\w+)"/g)) commands.set(name, new Set());
	const body = source.match(/^func cli\([\s\S]*?^}/m)?.[0] ?? '';
	for (const [, names] of body.matchAll(/case ("[^:]*"):/g))
		for (const [, name] of names.matchAll(/"(\w+)"/g)) commands.set(name, new Set());
	for (const [, name, flags] of source.matchAll(/NewFlagSet\("(\w+)[" ]([\s\S]*?)^}/gm))
		for (const [, flag] of flags.matchAll(/fs\.\w+\((?:&[\w.]+, )?"([\w-]+)"/g)) commands.get(name)?.add(flag.length > 1 ? `--${flag}` : `-${flag}`);
	return commands;
}

/** Every `diffharbor …` in an example or in the text is a command of the program, with options it has. */
export function commands(page: string, markdown: string, known: Map<string, Set<string>>): string[] {
	const scripts = split(markdown).flatMap(({ code, text }) => {
		if (!code) return [...text.matchAll(/`(diffharbor [^`]+)`/g)].map((m) => m[1]);
		const [, language, body] = text.match(/^`{3,}(\w*)[^\n]*\n([\s\S]*?)\n?`{3,}\s*$/) ?? [];
		return language === 'sh' ? [body] : language === 'console' ? consoleCommands(body) : [];
	});
	return scripts.flatMap(shell).flatMap(([program, name, ...rest]) => {
		if (program !== 'diffharbor' || name === undefined) return [];
		const options = known.get(name);
		if (!options) return [`${page}: no such command: diffharbor ${name}`];
		return rest
			.filter((word) => /^--?\w/.test(word) && !options.has(word.split('=')[0]))
			.map((word) => `${page}: diffharbor ${name} has no ${word}`);
	});
}

/** The first column of the tables: every name in it is one the program has, and all it has are there. */
export function names(page: string, markdown: string, expected: Set<string>): string[] {
	const found = new Set(
		[...markdown.matchAll(/^\| (`[^|]*) \|/gm)].flatMap((row) => [...row[1].matchAll(/`([^`]+)`/g)].map((m) => m[1]))
	);
	return [
		...[...expected].filter((name) => !found.has(name)).map((name) => `${page}: ${name} is missing`),
		...[...found].filter((name) => !expected.has(name)).map((name) => `${page}: there is no ${name}`),
	];
}

type Schema = { properties?: Record<string, Schema> };

/** The keys of review.json, nested ones as `learnings.max`. */
export const keys = ({ properties = {} }: Schema, prefix = ''): string[] =>
	Object.entries(properties).flatMap(([key, schema]) => [prefix + key, ...keys(schema, `${prefix}${key}.`)]);

/** Every page is in llms.txt once, and every address in it exists. */
export function llms(text: string, files: Set<string>, origin: string): string[] {
	const listed = [...text.matchAll(/^- \[.*?\]\((.*?)\)/gm)].map((m) => m[1].replace(origin, ''));
	return [
		...listed.filter((l, i) => !files.has(l) || listed.indexOf(l) !== i).map((l) => `llms.txt: ${l} does not exist or is there twice`),
		...[...files].filter((f) => f.endsWith('.md') && !listed.includes(f)).map((f) => `llms.txt: ${f} is missing`),
	];
}

if (import.meta.main) {
	const root = new URL('..', import.meta.url).pathname;
	const read = (path: string) => readFileSync(root + path, 'utf8');

	const files = new Set([...new Glob('**/*').scanSync(`${root}dist`)].map((file) => `${base}/${file}`));
	const html = Object.fromEntries(
		[...files]
			.filter((f) => f.endsWith('.html'))
			.map((f) => [f.replace(/index\.html$/, ''), read(`dist${f.slice(base.length)}`)])
	);
	const sources = [...new Glob('**/*.{md,mdx}').scanSync(`${root}src/content/docs`)];
	const known = program(read('../cmd/diffharbor/main.go') + read('../cmd/diffharbor/cli.go') + read('../cmd/diffharbor/localserver.go'));
	// What compose.example.yml hands the server, and what only some servers, the CLI or the installer read.
	const variables = new Set([
		...[...read('../compose.example.yml').matchAll(/^ {6}(?:# )?([A-Z][A-Z0-9_]+):/gm)].map((m) => m[1]),
		...['DATA_DIR', 'CACHE_DIR'],
		...['DIFFHARBOR_URL', 'DIFFHARBOR_TOKEN', 'DIFFHARBOR_INSTALL_DIR', 'DIFFHARBOR_DOWNLOAD'],
	]);
	variables.delete('DOCKER_TLS_CERTDIR'); // the dind service's

	const problems = [
		...(await links(html, files, site)),
		...sources.flatMap((file) => {
			const source = read(`src/content/docs/${file}`);
			return [...wording(file, source), ...commands(file, source, known)];
		}),
		...names('reference/environment.md', read('src/content/docs/reference/environment.md'), variables),
		...names(
			'reference/review-json.md',
			read('src/content/docs/reference/review-json.md'),
			new Set(keys(JSON.parse(read('public/review.schema.json'))))
		),
		...llms(read('dist/llms.txt'), files, site),
		// Released versions link to these. Where they lead is checked with the links.
		...Object.keys(moved).filter((page) => !html[`${base}/${page}/`]).map((page) => `/${page}/ is gone`),
	];
	problems.forEach((problem) => console.error(problem));
	console.log(problems.length ? `${problems.length} problems` : `Checked ${Object.keys(html).length} pages: no problems`);
	process.exit(problems.length ? 1 : 0);
}
