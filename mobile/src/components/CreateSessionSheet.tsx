import React, {
  forwardRef,
  useCallback,
  useEffect,
  useMemo,
  useState,
} from 'react';
import {
  ActivityIndicator,
  Alert,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  TouchableOpacity,
  View,
} from 'react-native';
import {
  BottomSheetModal,
  BottomSheetView,
  BottomSheetBackdrop,
  BottomSheetScrollView,
} from '@gorhom/bottom-sheet';
import type { BottomSheetBackdropProps } from '@gorhom/bottom-sheet';
import Ionicons from '@expo/vector-icons/Ionicons';
import { api } from '../api/client';
import { sessionApi, type CreateSessionRequest } from '../api/sessions';
import type { Bot, BotProject, BranchInfo, Project, ProjectRepositoryBinding, Repository, Session, SessionKind } from '../api/types';
import { useThemeColors } from '../theme/useTheme';
import { radius, spacing, typography } from '../theme/tokens';

interface CreateSessionSheetProps {
  projectId?: number;
  botId?: number;
  defaultTitle?: string;
  onCreated: (session?: Session) => void;
}

interface RepoSelection {
  selected: boolean;
  branch: string;
}

export const CreateSessionSheet = forwardRef<BottomSheetModal, CreateSessionSheetProps>(
  function CreateSessionSheet({ projectId, botId, defaultTitle, onCreated }, ref) {
    const colors = useThemeColors();

    const [title, setTitle] = useState(defaultTitle ?? '');
    const [kind, setKind] = useState<SessionKind>('agent');
    const [selectedProjectId, setSelectedProjectId] = useState<number | null>(projectId ?? null);
    const [selectedBotId, setSelectedBotId] = useState<number | null>(botId ?? null);
    const [projects, setProjects] = useState<Project[]>([]);
    const [bots, setBots] = useState<Bot[]>([]);
    const [allRepos, setAllRepos] = useState<Repository[]>([]);
    const [bindings, setBindings] = useState<ProjectRepositoryBinding[]>([]);
    const [branchesByRepo, setBranchesByRepo] = useState<Record<number, string[]>>({});
    const [selectionByRepo, setSelectionByRepo] = useState<Record<number, RepoSelection>>({});
    const [noRepo, setNoRepo] = useState(false);
    const [loading, setLoading] = useState(false);
    const [submitting, setSubmitting] = useState(false);

    const snapPoints = useMemo(() => ['85%'], []);

    const renderBackdrop = useCallback(
      (props: BottomSheetBackdropProps) => (
        <BottomSheetBackdrop
          {...props}
          disappearsOnIndex={-1}
          appearsOnIndex={0}
          opacity={0.5}
        />
      ),
      [],
    );

    const loadProjectContext = useCallback(async (pid: number, repos: Repository[]) => {
      const [bindingList, branchResults] = await Promise.all([
        api
          .get<ProjectRepositoryBinding[]>(`/projects/${pid}/repositories`)
          .catch(() => [] as ProjectRepositoryBinding[]),
        Promise.all(
          repos.map(async (r) => {
            try {
              const info = await api.get<BranchInfo>(`/repositories/${r.id}/branches`);
              return { id: r.id, branches: info?.branches ?? [] };
            } catch {
              return { id: r.id, branches: [] as string[] };
            }
          }),
        ),
      ]);
      const safeBindings = bindingList ?? [];
      setBindings(safeBindings);
      const bindingByRepoId: Record<number, ProjectRepositoryBinding> = {};
      for (const b of safeBindings) bindingByRepoId[b.repository_id] = b;
      const initSelection: Record<number, RepoSelection> = {};
      for (const r of repos) {
        const b = bindingByRepoId[r.id];
        initSelection[r.id] = {
          selected: b != null,
          branch: b?.project_default_branch || b?.repo_default_branch || r.default_branch || 'main',
        };
      }
      setSelectionByRepo(initSelection);
      const branchMap: Record<number, string[]> = {};
      for (const { id, branches } of branchResults) branchMap[id] = branches;
      setBranchesByRepo(branchMap);
      if (safeBindings.length === 0) setNoRepo(true);
    }, []);

    const loadData = useCallback(async () => {
      setLoading(true);
      try {
        const [projList, botList, repoList] = await Promise.all([
          api.get<Project[]>('/projects').catch(() => [] as Project[]),
          api.get<Bot[]>('/bots').catch(() => [] as Bot[]),
          api.get<Repository[]>('/repositories').catch(() => [] as Repository[]),
        ]);
        setProjects(projList ?? []);
        setBots(botList ?? []);
        setAllRepos(repoList ?? []);

        if (projectId != null) {
          await loadProjectContext(projectId, repoList ?? []);
        }
      } catch (err) {
        console.warn('CreateSessionSheet load error:', err);
        Alert.alert('加载数据失败', '请稍后重试');
      } finally {
        setLoading(false);
      }
    }, [projectId, loadProjectContext]);

    // Load repo bindings/branches whenever a project is chosen dynamically
    // (e.g. creating from the global Sessions tab).
    useEffect(() => {
      if (selectedProjectId == null || projectId === selectedProjectId) return;
      if (allRepos.length === 0) return;
      loadProjectContext(selectedProjectId, allRepos).catch(() => {});
    }, [selectedProjectId, projectId, allRepos, loadProjectContext]);

    const handleSheetChange = useCallback(
      (index: number) => {
        if (index === 0) {
          setTitle(defaultTitle ?? '');
          setKind('agent');
          setSelectedProjectId(projectId ?? null);
          setSelectedBotId(botId ?? null);
          setAllRepos([]);
          setBindings([]);
          setBranchesByRepo({});
          setSelectionByRepo({});
          setNoRepo(false);
          loadData();
        }
      },
      [loadData, defaultTitle, projectId, botId],
    );

    const toggleRepo = (repoId: number) => {
      setSelectionByRepo((prev) => ({
        ...prev,
        [repoId]: { ...prev[repoId], selected: !prev[repoId]?.selected },
      }));
    };

    const pickBranch = (repoId: number) => {
      const branches = branchesByRepo[repoId] ?? [];
      if (branches.length === 0) {
        Alert.alert('暂无可选分支', '该仓库没有可选分支，将使用默认分支');
        return;
      }
      Alert.alert('选择基线分支', '', [
        ...branches.map((b) => ({
          text: b,
          onPress: () =>
            setSelectionByRepo((prev) => ({
              ...prev,
              [repoId]: { ...prev[repoId], branch: b },
            })),
        })),
        { text: '取消', style: 'cancel' as const },
      ]);
    };

    const handleSubmit = async () => {
      if (!title.trim()) {
        Alert.alert('请填写名称', '会话名称为必填项');
        return;
      }
      if (selectedProjectId == null && selectedBotId == null) {
        Alert.alert('请选择项目或 Bot', '会话必须绑定项目或 Bot 之一');
        return;
      }
      if (submitting) return;
      if (selectedProjectId != null && selectedBotId != null) {
        try {
          const bound = await sessionApi.listBotProjects(selectedBotId);
          if (!bound.some((bp) => bp.project_id === selectedProjectId)) {
            Alert.alert('Bot 未绑定该项目', '请先在桌面端将该 Bot 绑定到所选项目，或取消选择项目');
            return;
          }
        } catch {
          /* best effort — backend will also enforce the ACL */
        }
      }

      const selectedRepos = allRepos
        .filter((r) => selectionByRepo[r.id]?.selected)
        .map((r) => {
          const sel = selectionByRepo[r.id];
          return {
            repo_id: r.id,
            branch: sel.branch || r.default_branch || 'main',
          };
        });

      const body: CreateSessionRequest = {
        title: title.trim(),
        kind,
        project_id: selectedProjectId ?? undefined,
        bot_id: selectedBotId ?? undefined,
        repo_ids: selectedProjectId != null && !noRepo ? selectedRepos : undefined,
        no_repo: selectedProjectId == null ? true : noRepo,
      };

      setSubmitting(true);
      try {
        const created = await sessionApi.create(body);
        (ref as React.RefObject<BottomSheetModal>)?.current?.dismiss();
        onCreated(created);
      } catch (err: any) {
        console.warn('CreateSessionSheet submit error:', err);
        Alert.alert('创建失败', err?.message ?? '无法创建会话，请稍后重试');
      } finally {
        setSubmitting(false);
      }
    };

    return (
      <BottomSheetModal
        ref={ref}
        index={0}
        snapPoints={snapPoints}
        backdropComponent={renderBackdrop}
        onChange={handleSheetChange}
        enablePanDownToClose
        backgroundStyle={{ backgroundColor: colors.bg.surface, borderRadius: 20 }}
        handleIndicatorStyle={{ backgroundColor: colors.border.default, width: 36 }}
      >
        <BottomSheetView style={styles.container}>
          <BottomSheetScrollView
            style={styles.flex1}
            contentContainerStyle={styles.scrollContent}
            showsVerticalScrollIndicator={false}
          >
            <Text style={[styles.header, { color: colors.text.primary }]}>创建会话</Text>

            {/* 名称 */}
            <View style={styles.fieldGroup}>
              <Text style={[styles.label, { color: colors.text.secondary }]}>
                名称 <Text style={{ color: colors.status.error }}>*</Text>
              </Text>
              <TextInput
                style={[
                  styles.input,
                  {
                    backgroundColor: colors.bg.muted,
                    color: colors.text.primary,
                    borderColor: colors.border.default,
                  },
                ]}
                placeholder="会话名称..."
                placeholderTextColor={colors.text.tertiary}
                value={title}
                onChangeText={setTitle}
                maxLength={120}
              />
            </View>

            {/* 类型 */}
            <View style={styles.fieldGroup}>
              <Text style={[styles.label, { color: colors.text.secondary }]}>类型</Text>
              <View style={styles.chipRow}>
                {(['agent', 'terminal'] as const).map((k) => {
                  const active = kind === k;
                  return (
                    <TouchableOpacity
                      key={k}
                      onPress={() => setKind(k)}
                      style={[
                        styles.chip,
                        {
                          backgroundColor: active ? colors.brand.accent : colors.bg.muted,
                          borderColor: active ? colors.brand.accent : colors.border.default,
                        },
                      ]}
                    >
                      <Text
                        style={[
                          styles.chipText,
                          { color: active ? '#fff' : colors.text.secondary },
                        ]}
                      >
                        {k === 'agent' ? 'Agent' : '终端'}
                      </Text>
                    </TouchableOpacity>
                  );
                })}
              </View>
            </View>

            {/* 项目 */}
            {projectId == null && (
              <View style={styles.fieldGroup}>
                <Text style={[styles.label, { color: colors.text.secondary }]}>项目（可选）</Text>
                <View style={styles.chipRow}>
                  <TouchableOpacity
                    onPress={() => setSelectedProjectId(null)}
                    style={[
                      styles.chip,
                      {
                        backgroundColor: selectedProjectId == null ? colors.brand.accent : colors.bg.muted,
                        borderColor: selectedProjectId == null ? colors.brand.accent : colors.border.default,
                      },
                    ]}
                  >
                    <Text
                      style={[
                        styles.chipText,
                        { color: selectedProjectId == null ? '#fff' : colors.text.secondary },
                      ]}
                    >
                      无项目
                    </Text>
                  </TouchableOpacity>
                  {projects.map((p) => {
                    const active = selectedProjectId === p.id;
                    return (
                      <TouchableOpacity
                        key={p.id}
                        onPress={() => setSelectedProjectId(p.id)}
                        style={[
                          styles.chip,
                          {
                            backgroundColor: active ? colors.brand.accent : colors.bg.muted,
                            borderColor: active ? colors.brand.accent : colors.border.default,
                          },
                        ]}
                      >
                        <Text
                          style={[
                            styles.chipText,
                            { color: active ? '#fff' : colors.text.secondary },
                          ]}
                          numberOfLines={1}
                        >
                          {p.name}
                        </Text>
                      </TouchableOpacity>
                    );
                  })}
                </View>
              </View>
            )}

            {/* Bot */}
            {botId == null && (
              <View style={styles.fieldGroup}>
                <Text style={[styles.label, { color: colors.text.secondary }]}>Bot（可选）</Text>
                <View style={styles.chipRow}>
                  <TouchableOpacity
                    onPress={() => setSelectedBotId(null)}
                    style={[
                      styles.chip,
                      {
                        backgroundColor: selectedBotId == null ? colors.brand.accent : colors.bg.muted,
                        borderColor: selectedBotId == null ? colors.brand.accent : colors.border.default,
                      },
                    ]}
                  >
                    <Text
                      style={[
                        styles.chipText,
                        { color: selectedBotId == null ? '#fff' : colors.text.secondary },
                      ]}
                    >
                      无 Bot
                    </Text>
                  </TouchableOpacity>
                  {bots.map((b) => {
                    const active = selectedBotId === b.id;
                    return (
                      <TouchableOpacity
                        key={b.id}
                        onPress={() => setSelectedBotId(b.id)}
                        style={[
                          styles.chip,
                          {
                            backgroundColor: active ? colors.brand.accent : colors.bg.muted,
                            borderColor: active ? colors.brand.accent : colors.border.default,
                          },
                        ]}
                      >
                        <Text
                          style={[
                            styles.chipText,
                            { color: active ? '#fff' : colors.text.secondary },
                          ]}
                          numberOfLines={1}
                        >
                          {b.name}
                        </Text>
                      </TouchableOpacity>
                    );
                  })}
                </View>
              </View>
            )}

            {/* 仓库 — only when project is selected */}
            {selectedProjectId != null && (
              <View style={styles.fieldGroup}>
                <Text style={[styles.label, { color: colors.text.secondary }]}>仓库</Text>
                <TouchableOpacity
                  onPress={() => setNoRepo((v) => !v)}
                  style={styles.checkboxRow}
                >
                  <View
                    style={[
                      styles.checkbox,
                      { borderColor: colors.border.default },
                      noRepo && {
                        backgroundColor: colors.brand.accent,
                        borderColor: colors.brand.accent,
                      },
                    ]}
                  >
                    {noRepo && <Ionicons name="checkmark" size={14} color="#fff" />}
                  </View>
                  <Text style={[styles.checkboxLabel, { color: colors.text.secondary }]}>
                    不使用仓库（no_repo）
                  </Text>
                </TouchableOpacity>
                {!noRepo && (
                  <>
                    {loading ? (
                      <View style={styles.loadingBox}>
                        <ActivityIndicator size="small" color={colors.brand.accent} />
                      </View>
                    ) : allRepos.length === 0 ? (
                      <Text style={[styles.emptyText, { color: colors.text.tertiary }]}>
                        暂无可用仓库
                      </Text>
                    ) : (
                      allRepos.map((r) => {
                        const sel = selectionByRepo[r.id];
                        const checked = sel?.selected ?? false;
                        const branch = sel?.branch ?? '';
                        const bound = bindings.some((b) => b.repository_id === r.id);
                        return (
                          <View
                            key={r.id}
                            style={[styles.repoRow, { borderColor: colors.border.subtle }]}
                          >
                            <Pressable style={styles.repoMain} onPress={() => toggleRepo(r.id)}>
                              <View
                                style={[
                                  styles.checkbox,
                                  { borderColor: colors.border.default },
                                  checked && {
                                    backgroundColor: colors.brand.accent,
                                    borderColor: colors.brand.accent,
                                  },
                                ]}
                              >
                                {checked && <Ionicons name="checkmark" size={14} color="#fff" />}
                              </View>
                              <View style={styles.repoTextWrap}>
                                <Text style={[styles.repoName, { color: colors.text.primary }]} numberOfLines={1}>
                                  {r.name}
                                </Text>
                                {bound && (
                                  <Text style={[styles.repoBoundTag, { color: colors.brand.accent }]}>
                                    项目仓库
                                  </Text>
                                )}
                              </View>
                            </Pressable>
                            <Pressable
                              style={[
                                styles.branchPill,
                                {
                                  backgroundColor: colors.bg.muted,
                                  borderColor: colors.border.default,
                                  opacity: checked ? 1 : 0.4,
                                },
                              ]}
                              disabled={!checked}
                              onPress={() => pickBranch(r.id)}
                            >
                              <Ionicons name="git-branch-outline" size={12} color={colors.text.secondary} />
                              <Text style={[styles.branchText, { color: colors.text.secondary }]} numberOfLines={1}>
                                {branch}
                              </Text>
                            </Pressable>
                          </View>
                        );
                      })
                    )}
                  </>
                )}
              </View>
            )}
          </BottomSheetScrollView>

          <TouchableOpacity
            style={[
              styles.submitBtn,
              { backgroundColor: colors.brand.accent },
              (!title.trim() || submitting) && { opacity: 0.5 },
            ]}
            onPress={handleSubmit}
            disabled={!title.trim() || submitting}
            activeOpacity={0.8}
          >
            {submitting ? (
              <ActivityIndicator size="small" color="#fff" />
            ) : (
              <Text style={styles.submitText}>创建会话</Text>
            )}
          </TouchableOpacity>
        </BottomSheetView>
      </BottomSheetModal>
    );
  },
);

const styles = StyleSheet.create({
  container: { flex: 1, paddingHorizontal: spacing.xl, paddingBottom: spacing.xl },
  flex1: { flex: 1 },
  scrollContent: { paddingBottom: spacing.md },
  header: { ...typography.sectionHead, marginBottom: spacing.xl, marginTop: spacing.sm },
  fieldGroup: { marginBottom: spacing.lg },
  label: { ...typography.label, marginBottom: spacing.sm },
  input: {
    borderWidth: 1,
    borderRadius: radius.md,
    paddingHorizontal: spacing.md,
    paddingVertical: spacing.sm,
    ...typography.body,
  },
  chipRow: { flexDirection: 'row', flexWrap: 'wrap', gap: spacing.sm },
  chip: {
    paddingHorizontal: spacing.md,
    paddingVertical: spacing.xs + 2,
    borderRadius: radius.full,
    borderWidth: 1,
    maxWidth: 160,
  },
  chipText: { ...typography.caption, fontWeight: '500' },
  checkboxRow: { flexDirection: 'row', alignItems: 'center', gap: spacing.sm, marginBottom: spacing.sm },
  checkboxLabel: { ...typography.body },
  checkbox: {
    width: 20,
    height: 20,
    borderRadius: 4,
    borderWidth: 1.5,
    alignItems: 'center',
    justifyContent: 'center',
  },
  loadingBox: { paddingVertical: spacing.xl, alignItems: 'center' },
  emptyText: { ...typography.body },
  repoRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingVertical: spacing.md,
    borderBottomWidth: 1,
    gap: spacing.md,
  },
  repoBoundTag: { fontSize: 10, fontWeight: '500', marginTop: 2 },
  repoMain: { flexDirection: 'row', alignItems: 'center', flex: 1, gap: spacing.md },
  repoTextWrap: { flex: 1 },
  repoName: { ...typography.bodyMedium },
  branchPill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: spacing.sm,
    paddingVertical: 4,
    borderRadius: radius.full,
    borderWidth: 1,
    maxWidth: 140,
  },
  branchText: { ...typography.caption },
  submitBtn: {
    marginTop: spacing.md,
    borderRadius: radius.md,
    paddingVertical: spacing.md,
    alignItems: 'center',
    justifyContent: 'center',
    minHeight: 48,
  },
  submitText: { ...typography.bodyMedium, color: '#fff', fontWeight: '600' },
});
