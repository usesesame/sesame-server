export type Page = 'overview' | 'support' | 'users' | 'flags' | 'releases' | 'plans' | 'admins' | 'audit' | 'system'

export const pageNames: Record<Page, string> = {
  overview: 'Overview', support: 'Support', users: 'Users', flags: 'Feature flags', releases: 'Releases',
  plans: 'Product plans', admins: 'Administrators', audit: 'Audit log', system: 'System',
}

export const pageIcons: Record<Page, string> = {
  overview: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  support: 'M4 13V11a8 8 0 0 1 16 0v7q0 3-4 3h-3M4 12H3v5h4v-5zM20 12h1v5h-4v-5z',
  users: 'M14 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM3 20a7 5 0 0 1 14 0M17 5a3 3 0 0 1 0 6M18 15q3 1 3 5',
  flags: 'M5 21V4c6-4 8 4 15 0v10c-7 4-9-4-15 0',
  releases: 'M12 16V3m-5 5 5-5 5 5M4 14v6h16v-6',
  plans: 'M3 5h18v14H3zM3 10h18M7 15h4',
  admins: 'M12 2 4 5v6q0 7 8 11 8-4 8-11V5zM9 12l2 2 4-5',
  audit: 'M5 3h14v18H5zM9 8h6M9 12h6M9 16h3',
  system: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h1M7 17h1',
}
