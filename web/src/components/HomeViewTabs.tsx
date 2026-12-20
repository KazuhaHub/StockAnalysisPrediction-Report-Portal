import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import {
  App,
  Button,
  ConfigProvider,
  Dropdown,
  Form,
  Input,
  Modal,
  Radio,
  Tabs,
  Tag,
  Tooltip,
  Typography,
  type InputRef,
  type MenuProps,
} from "antd";
import {
  CheckOutlined,
  DownOutlined,
  EllipsisOutlined,
  HomeOutlined,
  PlusOutlined,
  StarOutlined,
} from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { confirmAction } from "./Confirm";
import {
  BUILTIN_VIEW_ID,
  LIVE_DAYS,
  VIEW_NAME_MAX,
  type SavedView,
} from "../lib/homeViews";
import { SEARCH_PAST } from "../lib/homeView";

// The saved views (ADR 0055 steps 2 and 3): one antd tab per view, at the start of the home bar. A tab's
// label is the view's name, with at most one small icon (a default, its meaning in a tooltip) and a dot
// while the open view differs from the one saved. Nothing to press lives inside a label, so the ink
// bar measures the name alone (frontend guidelines): revert and save (while changed), "+" (save as)
// and the ⋯ "manage views" menu sit in the tab bar's extra content, followed by the bar's own controls
// on a wider screen (a phone gives those a row of their own).
// The menu lists the site's views and the reader's own with the defaults tagged, then what can be
// done with the open view.

export type ViewScope = "shared" | "mine";
export interface ViewTab extends SavedView {
  scope: ViewScope;
}

export type ViewAction =
  | { kind: "select"; id: string }
  | { kind: "save" }
  | { kind: "revert" }
  | { kind: "saveAs"; name: string; scope: ViewScope }
  | { kind: "rename"; id: string; name: string }
  | { kind: "copy"; id: string }
  | { kind: "delete"; id: string }
  | { kind: "myDefault"; id: string | null }
  | { kind: "siteDefault"; id: string }
  | { kind: "share"; id: string }
  | { kind: "unshare"; id: string }
  | { kind: "liveDays"; days: number };

export interface HomeViewTabsProps {
  tabs: ViewTab[];
  current: string;
  dirty: boolean;
  admin: boolean;
  siteDefault: string;
  myDefault: string | null;
  liveDays: number;
  onAction: (a: ViewAction) => void;
  /** On a phone the ⋯ menu alone: revert, save and save as stay in it. */
  compact?: boolean;
  /** The bar's own controls, after the view actions on the tab bar's right. */
  extra?: ReactNode;
}

type Dialog = { kind: "saveAs" } | { kind: "rename"; tab: ViewTab } | null;

/** The room a menu opened under this element can take on screen, or null before it is laid out. */
function roomUnder(
  el: HTMLElement | null,
): { height: number; width: number } | null {
  const r = el?.getBoundingClientRect();
  if (!r) return null;
  // Opened under its trigger's right edge: as wide as fits between the screen's left gutter and that edge.
  return {
    height: Math.max(240, Math.floor(window.innerHeight - r.bottom - 16)),
    width: Math.max(200, Math.min(300, Math.floor(r.right - 12))),
  };
}

export default function HomeViewTabs({
  tabs,
  current,
  dirty,
  admin,
  siteDefault,
  myDefault,
  liveDays,
  onAction,
  compact,
  extra,
}: HomeViewTabsProps) {
  const { modal } = App.useApp();
  const { t } = useTranslation();
  const [dialog, setDialog] = useState<Dialog>(null);
  // The view list beside the tabs has every view (up to 30 shared, 20 of the reader's own and the
  // built-in one) and only that: past SEARCH_PAST a search box narrows it. The ⋯ menu acts on the open
  // view. Two short menus, each about one thing, instead of one long one about both.
  const [listOpen, setListOpen] = useState(false);
  const [query, setQuery] = useState("");
  // The room under the trigger when the list opens: the list scrolls inside it rather than run off-screen.
  const [listRoom, setListRoom] = useState<{
    height: number;
    width: number;
  } | null>(null);
  const listRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<InputRef>(null);
  const measureRoom = () => setListRoom(roomUnder(listRef.current));
  // Kept current while the list is open: a scroll or a resize changes the room under the trigger.
  useEffect(() => {
    if (!listOpen) return;
    const measureRoom = () => setListRoom(roomUnder(listRef.current));
    window.addEventListener("resize", measureRoom);
    window.addEventListener("scroll", measureRoom, true);
    return () => {
      window.removeEventListener("resize", measureRoom);
      window.removeEventListener("scroll", measureRoom, true);
    };
  }, [listOpen]);
  const [form] = Form.useForm<{ name: string; scope: ViewScope }>();
  const cur = tabs.find((x) => x.id === current) ?? tabs[0];
  const builtin = (v: ViewTab) => v.id === BUILTIN_VIEW_ID;
  const isSiteDefault = (v: ViewTab) =>
    v.id === (siteDefault || BUILTIN_VIEW_ID);
  // Readers may change a shared view on screen and keep the change only under a new name.
  const canWrite = (v: ViewTab) => !builtin(v) && (v.scope === "mine" || admin);

  // One dialog, one action: the form is a real <form>, so Enter submits it, and a second submit
  // (a double click on OK, Enter while the first is validating) must not repeat the action.
  const submitted = useRef(false);
  const openDialog = (d: NonNullable<Dialog>) => {
    submitted.current = false;
    form.setFieldsValue(
      d.kind === "rename"
        ? { name: d.tab.name }
        : {
            name: t("homeView.views.copyName", { name: cur.name }).slice(
              0,
              VIEW_NAME_MAX,
            ),
            scope: "mine",
          },
    );
    setDialog(d);
  };
  const submit = async () => {
    // A refused name stays in the dialog with its message; nothing else to do.
    const values = await form.validateFields().catch(() => null);
    if (!values || submitted.current) return;
    const { name, scope } = values;
    submitted.current = true;
    if (dialog?.kind === "rename")
      onAction({ kind: "rename", id: dialog.tab.id, name: name.trim() });
    else
      onAction({
        kind: "saveAs",
        name: name.trim(),
        scope: admin ? scope : "mine",
      });
    setDialog(null);
  };
  const confirmDelete = (v: ViewTab) =>
    confirmAction(
      modal,
      {
        title: t("homeView.views.deleteTitle", { name: v.name }),
        description:
          v.scope === "shared" ? t("homeView.views.deleteShared") : undefined,
        okText: t("homeView.views.deleteAction"),
        irreversible: true,
        onOk: () => onAction({ kind: "delete", id: v.id }),
      },
      t,
    );

  const actions = (v: ViewTab): NonNullable<MenuProps["items"]> => {
    const own = canWrite(v);
    const why = builtin(v)
      ? t("homeView.views.builtin")
      : own
        ? undefined
        : t("homeView.views.onlyAdmin");
    const extra = (text?: string) =>
      text ? <span className="rp-home-vmenu__extra">{text}</span> : undefined;
    const items: NonNullable<MenuProps["items"]> = [
      {
        key: "rename",
        label: t("homeView.views.rename"),
        disabled: !own,
        extra: extra(why),
      },
      { key: "copy", label: t("homeView.views.copy") },
      {
        key: "myDefault",
        label:
          v.id === myDefault
            ? t("homeView.views.unsetMyDefault")
            : t("homeView.views.setMyDefault"),
      },
      {
        key: "delete",
        label: t("homeView.views.delete"),
        danger: true,
        disabled: !own || isSiteDefault(v),
        extra: extra(
          why ??
            (isSiteDefault(v) ? t("homeView.views.siteDefault") : undefined),
        ),
        title: isSiteDefault(v)
          ? t("homeView.views.deleteSiteDefault")
          : undefined,
      },
    ];
    if (admin) {
      items.push({ type: "divider" });
      items.push({
        type: "group",
        key: "g:admin",
        label: t("homeView.views.adminGroup"),
        children: [
          ...(v.scope === "shared"
            ? [
                {
                  key: "siteDefault",
                  label: isSiteDefault(v)
                    ? t("homeView.views.isSiteDefault")
                    : t("homeView.views.setSiteDefault"),
                  disabled: isSiteDefault(v),
                },
                ...(builtin(v)
                  ? []
                  : [
                      {
                        key: "unshare",
                        label: t("homeView.views.unshare"),
                        disabled: isSiteDefault(v),
                      },
                    ]),
              ]
            : [{ key: "share", label: t("homeView.views.share") }]),
          {
            key: "liveDays",
            label: t("homeView.views.liveDays"),
            children: LIVE_DAYS.map((d) => ({
              key: `liveDays:${d}`,
              label: t("homeView.date.lastDays", { count: d }),
              disabled: d === liveDays,
            })),
          },
        ],
      });
    }
    return items;
  };

  const saveBlocked = builtin(cur)
    ? t("homeView.views.builtinFixed")
    : canWrite(cur)
      ? ""
      : t("homeView.views.adminOnly");
  const tag = (v: ViewTab) =>
    isSiteDefault(v)
      ? t("homeView.views.siteDefault")
      : v.id === myDefault
        ? t("homeView.views.myDefault")
        : "";
  const viewItem = (v: ViewTab) => ({
    key: `v:${v.id}`,
    icon: (
      <CheckOutlined
        className={
          v.id === cur.id
            ? "rp-home-vpick__check"
            : "rp-home-vpick__check rp-home-vpick__check--off"
        }
      />
    ),
    label: (
      <span className="rp-home-vpick__item" title={v.name}>
        <span className="rp-home-vpick__name">{v.name}</span>
        {tag(v) && (
          <Tag color="blue" className="rp-home-vpick__tag">
            {tag(v)}
          </Tag>
        )}
      </span>
    ),
  });
  const searchable = tabs.length > SEARCH_PAST;
  const q = searchable ? query.trim().toLowerCase() : "";
  const group = (scope: ViewScope) =>
    tabs.filter(
      (x) => x.scope === scope && (!q || x.name.toLowerCase().includes(q)),
    );
  const shared = group("shared");
  const mine = group("mine");
  const listItems: NonNullable<MenuProps["items"]> = [
    ...(shared.length
      ? [
          {
            type: "group" as const,
            key: "g:shared",
            label: t("homeView.views.shared"),
            children: shared.map(viewItem),
          },
        ]
      : []),
    ...(mine.length
      ? [
          {
            type: "group" as const,
            key: "g:mine",
            label: t("homeView.views.mine"),
            children: mine.map(viewItem),
          },
        ]
      : []),
  ];
  if (!listItems.length)
    listItems.push({
      key: "none",
      label: t("homeView.views.noMatch"),
      disabled: true,
    });
  // Save and revert are there only while the open view differs from the one saved, and only where the
  // buttons beside the tabs are not (a phone): never the same action twice on one screen.
  const menuItems: NonNullable<MenuProps["items"]> = [
    ...(dirty && compact
      ? [
          {
            key: "save",
            label: t("homeView.views.save"),
            title: saveBlocked || undefined,
            disabled: !!saveBlocked,
            extra: saveBlocked ? (
              <span className="rp-home-vmenu__extra">
                {builtin(cur)
                  ? t("homeView.views.builtin")
                  : t("homeView.views.onlyAdmin")}
              </span>
            ) : undefined,
          },
        ]
      : []),
    { key: "saveAs", label: t("homeView.views.saveAs") },
    ...(dirty && compact
      ? [{ key: "revert", label: t("homeView.views.revert") }]
      : []),
    { type: "divider" },
    ...actions(cur),
  ];
  const onList: MenuProps["onClick"] = ({ key }) => {
    if (key.startsWith("v:")) onAction({ kind: "select", id: key.slice(2) });
  };
  const onMenu: MenuProps["onClick"] = ({ key }) => {
    const v = cur;
    if (key === "save") onAction({ kind: "save" });
    else if (key === "saveAs") openDialog({ kind: "saveAs" });
    else if (key === "revert") onAction({ kind: "revert" });
    else if (key === "rename") openDialog({ kind: "rename", tab: v });
    else if (key === "copy") onAction({ kind: "copy", id: v.id });
    else if (key === "myDefault")
      onAction({ kind: "myDefault", id: v.id === myDefault ? null : v.id });
    else if (key === "delete") confirmDelete(v);
    else if (key === "siteDefault") onAction({ kind: "siteDefault", id: v.id });
    else if (key === "share") onAction({ kind: "share", id: v.id });
    else if (key === "unshare") onAction({ kind: "unshare", id: v.id });
    else if (key.startsWith("liveDays:"))
      onAction({ kind: "liveDays", days: Number(key.slice(9)) });
  };
  // A default's small icon, its meaning named and shown on hover; never a text badge on the bar.
  const defaultIcon = (v: ViewTab) => {
    const meaning = isSiteDefault(v)
      ? t("homeView.views.siteDefault")
      : v.id === myDefault
        ? t("homeView.views.myDefault")
        : "";
    if (!meaning) return undefined;
    const Icon = isSiteDefault(v) ? HomeOutlined : StarOutlined;
    return (
      <Tooltip title={meaning}>
        <Icon className="rp-home-vtab__icon" aria-label={meaning} role="img" />
      </Tooltip>
    );
  };
  const items = tabs.map((v) => ({
    key: v.id,
    icon: defaultIcon(v),
    label: (
      <span className="rp-home-vtab">
        {v.name}
        {/* Out of the text's flow: the label (and the ink bar under it) keeps the name's width. */}
        {dirty && v.id === cur.id && (
          <>
            <span className="rp-home-vtab__dot" aria-hidden />
            <span className="rp-sr-only">{t("homeView.views.dirty")}</span>
          </>
        )}
      </span>
    ),
  }));

  const viewActions = (
    <span className="rp-home-vactions" data-rp-item="vactions">
      {dirty && !compact && (
        <>
          <Button onClick={() => onAction({ kind: "revert" })}>
            {t("homeView.views.revert")}
          </Button>
          {!saveBlocked && (
            <Button type="primary" onClick={() => onAction({ kind: "save" })}>
              {t("homeView.views.save")}
            </Button>
          )}
        </>
      )}
      {!compact && (
        // Where saving in place is not allowed, this is how a change is kept: it says why.
        <Tooltip
          title={
            dirty && saveBlocked ? saveBlocked : t("homeView.views.saveAs")
          }
        >
          <Button
            type={dirty && saveBlocked ? "primary" : "text"}
            ghost={!!(dirty && saveBlocked)}
            icon={<PlusOutlined />}
            aria-label={t("homeView.views.saveAs")}
            onClick={() => openDialog({ kind: "saveAs" })}
          />
        </Tooltip>
      )}
      <Dropdown
        menu={{
          items: listItems,
          onClick: onList,
          selectable: true,
          selectedKeys: [`v:${cur.id}`],
        }}
        trigger={["click"]}
        placement="bottomRight"
        open={listOpen}
        onOpenChange={(open) => {
          setListOpen(open);
          if (open) {
            measureRoom();
            // Typing can start at once with a mouse; a touch screen keeps its keyboard down until asked.
            if (searchable && window.matchMedia?.("(pointer: fine)").matches)
              setTimeout(
                () => searchRef.current?.focus({ preventScroll: true }),
                0,
              );
          } else setQuery("");
        }}
        popupRender={(menu) => (
          <div
            className="rp-home-vlist"
            style={
              listRoom
                ? ({
                    "--rp-home-vlist-room": `${listRoom.height}px`,
                    "--rp-home-vlist-width": `${listRoom.width}px`,
                  } as CSSProperties)
                : undefined
            }
          >
            {searchable && (
              <div className="rp-home-vlist__search">
                <Input
                  ref={searchRef}
                  type="search"
                  allowClear
                  aria-label={t("homeView.views.search")}
                  placeholder={t("homeView.views.search")}
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </div>
            )}
            {menu}
          </div>
        )}
      >
        <Button
          ref={listRef}
          type="text"
          icon={<DownOutlined />}
          aria-label={t("homeView.views.list")}
          title={t("homeView.views.list")}
        />
      </Dropdown>
      <Dropdown
        menu={{ items: menuItems, onClick: onMenu }}
        trigger={["click"]}
        placement="bottomRight"
        rootClassName="rp-home-vmenu"
      >
        <Button
          type="text"
          icon={<EllipsisOutlined />}
          aria-label={t("homeView.views.manage")}
          title={t("homeView.views.manage")}
        />
      </Dropdown>
    </span>
  );

  return (
    <>
      {/* Each tab carries side padding, and antd sizes the underline to the whole tab, so it runs a
          little past a short label ("全部") and still starts on the column's left edge. A larger
          indicator would hang past that edge instead. */}
      <ConfigProvider
        theme={{
          components: {
            Tabs: {
              horizontalItemPadding: "12px 8px",
              horizontalItemGutter: 16,
            },
          },
        }}
      >
        <Tabs
          className="rp-home-vtabs"
          activeKey={cur.id}
          onChange={(id) => onAction({ kind: "select", id })}
          items={items}
          tabBarExtraContent={{
            right: (
              <div className="rp-home-vtabs__extra">
                {viewActions}
                {extra}
              </div>
            ),
          }}
        />
      </ConfigProvider>
      <Modal
        open={!!dialog}
        title={
          dialog?.kind === "rename"
            ? t("homeView.views.renameTitle")
            : t("homeView.views.saveAs")
        }
        okText={
          dialog?.kind === "rename" ? t("common.ok") : t("homeView.views.save")
        }
        cancelText={t("common.cancel")}
        onOk={submit}
        onCancel={() => setDialog(null)}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" preserve={false} onFinish={submit}>
          <Form.Item
            name="name"
            label={t("homeView.views.nameLabel")}
            rules={[
              {
                required: true,
                whitespace: true,
                message: t("homeView.views.nameLabel"),
              },
              { max: VIEW_NAME_MAX },
            ]}
          >
            <Input maxLength={VIEW_NAME_MAX} autoFocus />
          </Form.Item>
          {dialog?.kind === "saveAs" &&
            (admin ? (
              <Form.Item name="scope" initialValue="mine">
                <Radio.Group
                  optionType="button"
                  options={[
                    { value: "mine", label: t("homeView.views.scopeMine") },
                    { value: "shared", label: t("homeView.views.scopeShared") },
                  ]}
                />
              </Form.Item>
            ) : (
              <Typography.Text type="secondary">
                {t("homeView.views.mineHint")}
              </Typography.Text>
            ))}
        </Form>
      </Modal>
    </>
  );
}
