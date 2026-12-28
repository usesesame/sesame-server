export type Page = 'overview' | 'support' | 'users' | 'mail' | 'flags' | 'releases' | 'plans' | 'admins' | 'audit' | 'system'

export const pageNames: Record<Page, string> = {
  overview: 'Overview', support: 'Support', users: 'Accounts', mail: 'Mail', flags: 'Feature flags', releases: 'Releases',
  plans: 'Plans', admins: 'Administrators', audit: 'Audit log', system: 'System',
}

export const pageGroups: Page[][] = [['overview', 'support', 'users', 'mail'], ['releases', 'flags', 'plans'], ['system', 'admins', 'audit']]

export const pageIcons: Record<Page, string> = {
  overview: 'M4 4h6.500v6.500H4zM13.500 4H20v6.500h-6.500zM4 13.500h6.500V20H4zM13.500 13.500H20V20h-6.500z',
  support: 'M4 5h16v11H10l-4.500 4v-4H4z',
  users: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM4.500 20c.8-3.500 3.700-5 7.500-5s6.700 1.500 7.500 5',
  mail: 'M3.500 6h17v12.500h-17zM4 7l8 6 8-6',
  flags: 'M5.500 21V4c5-3 7.500 3 13 0v9.500c-5.500 3-8-3-13 0',
  releases: 'M12 15V4M7.500 8.500 12 4l4.500 4.500M4 14v6h16v-6',
  plans: 'M3.500 5.500h17v13h-17zM3.500 10h17M7 14.500h4',
  admins: 'M12 3 4.500 6v5.500c0 4.500 3 7.500 7.500 9.500 4.500-2 7.500-5 7.500-9.500V6zM9 12l2.200 2.200L15.200 10',
  audit: 'M6 3.500h12v17H6zM9 8h6M9 12h6M9 16h3.500',
  system: 'M4 4.500h16v6H4zM4 13.500h16v6H4zM7.500 7.500h.1M7.500 16.500h.1',
}
