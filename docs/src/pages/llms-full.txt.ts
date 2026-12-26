import type { APIRoute } from 'astro';
import { allPages, markdown } from '../lib/pages';

export const GET: APIRoute = async () =>
	markdown((await allPages()).map((page) => page.markdown).join('\n'), 'text/plain');
