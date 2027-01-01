/** The pages in reading order: the sidebar and llms.txt. */
export const pages = [
	{ label: "What's DiffHarbor", slug: 'overview' },
	{ label: 'Quick Start', slug: 'quick-start' },
	{
		label: 'Review',
		items: [
			{ label: 'How a Review Works', slug: 'review/how-it-works' },
			{ label: 'Findings', slug: 'review/findings' },
			{ label: 'Verification', slug: 'review/verification' },
			{ label: 'Talking to the Bot', slug: 'review/chat' },
			{ label: 'Learnings', slug: 'review/learnings' },
			{ label: 'Out of Scope', slug: 'review/out-of-scope' },
			{ label: 'The Report', slug: 'review/report' },
		],
	},
	{
		label: 'Your Repo',
		items: [
			{ label: 'Rules & Skills', slug: 'repo/rules' },
			{ label: 'Choosing What to Review', slug: 'repo/scope' },
			{ label: 'Checks', slug: 'repo/checks' },
			{ label: 'Large PRs', slug: 'repo/large-prs' },
			{ label: 'Extra Passes', slug: 'repo/passes' },
			{ label: 'Routes', slug: 'repo/routes' },
			{ label: 'Your Docs & Wiki', slug: 'repo/reference-docs' },
		],
	},
	{
		label: 'Without a Server',
		items: [
			{ label: 'The CI Job', slug: 'ci/overview' },
			{ label: 'GitHub Actions', slug: 'ci/github' },
			{ label: 'GitLab CI', slug: 'ci/gitlab' },
			{ label: 'Forgejo Actions', slug: 'ci/forgejo' },
		],
	},
	{
		label: 'Terminal',
		items: [
			{ label: 'The CLI', slug: 'terminal/cli' },
			{ label: 'The Terminal UI', slug: 'terminal/ui' },
			{ label: 'Coding Agents', slug: 'terminal/agents' },
		],
	},
	{
		label: 'Host',
		items: [
			{ label: 'Running the Server', slug: 'host/server' },
			{ label: 'Security', slug: 'host/security' },
			{ label: 'GitHub', slug: 'host/github' },
			{ label: 'GitLab', slug: 'host/gitlab' },
			{ label: 'Forgejo', slug: 'host/forgejo' },
			{ label: 'Models', slug: 'host/models' },
			{ label: 'Queue & Parallel Jobs', slug: 'host/queue' },
			{ label: 'Outcomes & Cost', slug: 'host/stats' },
			{ label: 'Troubleshooting', slug: 'host/troubleshooting' },
		],
	},
	{
		label: 'Host Extras',
		items: [
			{ label: 'Tickets', slug: 'host/tickets' },
			{ label: 'Serving Reports', slug: 'host/reports' },
			{ label: 'Branding Reports', slug: 'host/branding' },
			{ label: 'npm Registries', slug: 'host/npm-registries' },
			{ label: 'Knowledge Sources', slug: 'host/knowledge' },
		],
	},
	{
		label: 'Reference',
		items: [
			{ label: 'review.yaml', slug: 'reference/review-json' },
			{ label: 'Environment Variables', slug: 'reference/environment' },
			{ label: 'CLI Commands', slug: 'reference/commands' },
			{ label: 'Knowledge Source API', slug: 'reference/remote-adapters' },
			{ label: 'Contributing', slug: 'reference/development' },
		],
	},
];
