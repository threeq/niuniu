import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/react';
import { ProjectLayout } from './project-layout';
import * as projectsHook from '@/lib/hooks/use-projects';

const routerMock = vi.hoisted(() => ({
  params: { id: '1' } as Record<string, string>,
  search: {} as { tab?: string; section?: string },
  navigate: vi.fn(),
}));

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, to: _to, params: _params, ...rest }: React.AnchorHTMLAttributes<HTMLAnchorElement> & { to?: string; params?: unknown }) => (
    <a {...rest}>{children}</a>
  ),
  useParams: () => routerMock.params,
  useNavigate: () => routerMock.navigate,
  useSearch: () => routerMock.search,
}));

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    lastOpenedProject: null,
    setLastOpenedProject: vi.fn(),
  }),
}));

vi.mock('@/components/dialogs/new-project-dialog', () => ({
  NewProjectDialog: () => null,
}));

const detailProps = vi.hoisted(() => ({
  last: null as { projectId: string; initialTab?: string; initialSettingsSection?: string } | null,
}));

vi.mock('./project-detail-page', () => ({
  ProjectDetailPage: (props: { projectId: string; initialTab?: string; initialSettingsSection?: string }) => {
    detailProps.last = props;
    return <div data-testid="project-detail" />;
  },
}));

const projects = [
  {
    id: 1,
    name: 'Alpha',
    description: 'Alpha desc',
    status: 'active',
    owner: { type: 'user', id: 1 },
    issue_stats: [
      { column_name: 'Todo', count: 2 },
      { column_name: 'Done', count: 3 },
    ],
    ws_stats: [{ status: 'running', count: 4 }],
  },
];

describe('ProjectLayout sidebar', () => {
  beforeEach(() => {
    routerMock.params = { id: '1' };
    routerMock.search = {};
    routerMock.navigate.mockReset();
    detailProps.last = null;
    vi.restoreAllMocks();
    vi.spyOn(projectsHook, 'useProjectsWithStats').mockReturnValue({
      projects: projects as any,
      isLoading: false,
    });
  });

  it('renders project name and description without issue completion or workspace stats', () => {
    render(<ProjectLayout />);

    expect(screen.getAllByText('Alpha').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Alpha desc').length).toBeGreaterThan(0);
    expect(screen.queryByText('完成 3/5')).not.toBeInTheDocument();
    expect(screen.queryByText(/运行/)).not.toBeInTheDocument();
    expect(document.querySelector('[title="3/5 (60%)"]')).toBeNull();
  });

  it('maps legacy ?tab=kanban deep links to the default resources tab', () => {
    routerMock.search = { tab: 'kanban', section: 'board' };
    render(<ProjectLayout />);

    expect(detailProps.last).toMatchObject({
      projectId: '1',
      initialTab: 'settings',
      initialSettingsSection: 'board',
    });
  });

  it('keeps ?tab=memory deep links on the memory tab', () => {
    routerMock.search = { tab: 'memory' };
    render(<ProjectLayout />);

    expect(detailProps.last).toMatchObject({
      projectId: '1',
      initialTab: 'memory',
    });
  });
});
