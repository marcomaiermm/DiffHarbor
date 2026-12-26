import { describe, expect, test } from 'bun:test';
import { commands, keys, links, llms, names, program, shell, wording } from '../scripts/check';
import { consoleCommands } from '../src/lib/console.mjs';
import { plain } from '../src/lib/markdown';

const site = 'https://docs.test';

describe('links', () => {
	const files = new Set(['/a/index.html', '/b/index.html', '/b.md']);
	const check = (href: string) =>
		links({ '/a/': `<a href="${href}">x</a>`, '/b/': '<h2 id="there">x</h2>' }, files, site);

	test.each(['/b/', '/b/#there', '../b/#there', '/b.md', '#_top', 'https://other.test/x'])('%s holds', async (href) => {
		expect(await check(href)).toEqual([]);
	});
	test('a page that is gone', async () => {
		expect(await check('/c/')).toEqual(['/a/: /c/ leads to no page']);
	});
	test('a section that was renamed', async () => {
		expect(await check('/b/#gone')).toEqual(['/a/: /b/#gone leads to no section']);
	});
});

describe('wording', () => {
	test.each([
		['You simply run it.', '"simply"'],
		['It works — always.', 'em dash'],
		['It works!', 'exclamation mark'],
		['Install diffharbor first.', 'the product is'],
		['Install Diffharbor first.', 'the product is'],
		[`${'word '.repeat(30)}end.`, '31 words'],
		['- Fine.\n- Just this.', '"Just"'],
		['| a | b |\n| --- | --- |\n| x | easy |', '"easy"'],
		['## One Two Three Four Five Six', 'heading over 5 words'],
	])('%p', (text, problem) => {
		const found = wording('p', text);
		expect(found).toHaveLength(1);
		expect(found[0]).toContain(problem);
	});
	test('the description counts, code and comments do not', () => {
		expect(wording('p', '---\ntitle: T\ndescription: It is easy.\n---\n\nText.')).toHaveLength(1);
		expect(wording('p', 'Run `diffharbor review`:\n\n```sh\ndiffharbor review # just — easy!\n```\n')).toEqual([]);
		expect(wording('p', 'DiffHarbor reviews.\n\n<!-- just -->\n')).toEqual([]);
	});
});

describe('commands', () => {
	const known = program(`
	if len(os.Args) > 1 && os.Args[1] == "stats" {
func cli(cmd string, args []string) bool {
	case "review":
	case "version", "--version":
}
func reviewCmd() {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.BoolVar(&o.uncommitted, "uncommitted", false, "x")
	asJSON := fs.Bool("json", false, "x")
}`);
	const check = (body: string, language = 'sh') => commands('p', `\`\`\`${language}\n${body}\n\`\`\`\n`, known);

	test.each(['diffharbor review --uncommitted --json', 'diffharbor stats acme/api', 'diffharbor version', 'ls # diffharbor x'])(
		'%p holds',
		(script) => {
			expect(check(script)).toEqual([]);
		}
	);
	test('an option or a command the program does not have', () => {
		expect(check('diffharbor review --fast')).toEqual(['p: diffharbor review has no --fast']);
		expect(check('true && diffharbor revue')).toEqual(['p: no such command: diffharbor revue']);
		expect(commands('p', 'Run `diffharbor revue`.', known)).toHaveLength(1);
	});
	test('a console block: commands count, output does not', () => {
		expect(check('$ diffharbor version\ndiffharbor nothing\n$ diffharbor revue', 'console')).toHaveLength(1);
		expect(consoleCommands('$ a \\\n  --b\noutput\n$ ls')).toEqual(['a \\\n  --b', 'ls']);
	});
	test('shell words', () => {
		expect(shell(`a "b c" d'e f'; g`)).toEqual([['a', 'b c', 'de f'], ['g']]);
	});
});

describe('reference', () => {
	test('has every name once the program has it, and no other', () => {
		const page = '| Variable | |\n| --- | --- |\n| `A`, `B` | See `C`. |\n';
		expect(names('p', page, new Set(['A', 'B']))).toEqual([]);
		expect(names('p', page, new Set(['A', 'D']))).toEqual(['p: D is missing', 'p: there is no B']);
	});
	test('nested keys', () => {
		expect(keys({ properties: { a: {}, b: { properties: { c: {} } } } })).toEqual(['a', 'b', 'b.c']);
	});
});

describe('Markdown', () => {
	test('tabs are written out, comments go, links lead to Markdown, code stays', () => {
		const source = `import { Tabs } from 'x';

<Tabs>
<TabItem label="CLI">

\`\`\`sh
echo "<Tabs>" [x](/a/)
\`\`\`

</TabItem>
</Tabs>

<!-- x-release-please-start-version -->

See [B](/b/c/#d), \`<title>\` and [a file](/x.json).
`;
		expect(plain('p', 'T', source, site)).toBe(`# T

**CLI:**

\`\`\`sh
echo "<Tabs>" [x](/a/)
\`\`\`

See [B](${site}/b/c.md#d), \`<title>\` and [a file](${site}/x.json).
`);
	});
	test('an unknown component fails', () => {
		expect(() => plain('p', 'T', '<Steps>\n\nx\n\n</Steps>', site)).toThrow('<Steps>');
	});
	test('llms.txt lists each page once, and only pages that exist', () => {
		const files = new Set(['/a.md', '/b.md']);
		expect(llms(`- [A](${site}/a.md): x\n- [B](${site}/b.md): y`, files, site)).toEqual([]);
		expect(llms(`- [A](${site}/a.md): x\n- [C](${site}/c.md): y`, files, site)).toHaveLength(2);
	});
});
