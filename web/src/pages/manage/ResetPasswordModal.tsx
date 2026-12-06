import { App, Form, Input, Modal } from 'antd'
import { useTranslation } from 'react-i18next'
import { api, errText } from '../../api/client'
import { notifyError } from '../../lib/notify'

/** Sets a new password for one account (PUT /api/admin/users/{name}); shared by the list and the account page. */
export default function ResetPasswordModal({ username, onClose, onSaved }: {
  /** The account being reset; null keeps the dialog closed. */
  username: string | null
  onClose: () => void
  onSaved?: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [form] = Form.useForm()
  const save = async () => {
    const v = await form.validateFields()
    try {
      await api.put(`/api/admin/users/${encodeURIComponent(username!)}`, { password: v.password })
    } catch (e) {
      notifyError(errText(e, t))
      return
    }
    form.resetFields()
    onClose()
    message.success(t('common.saved'))
    onSaved?.()
  }
  return (
    <Modal
      open={!!username}
      title={`${t('users.newPassword')} — ${username ?? ''}`}
      onOk={save}
      onCancel={onClose}
      okText={t('common.save')}
      cancelText={t('common.cancel')}
      destroyOnHidden
    >
      <Form form={form} layout="vertical">
        <Form.Item name="password" label={t('users.newPassword')} rules={[{ required: true, min: 12, message: t('reset.tooShort') }]}>
          <Input.Password autoComplete="new-password" />
        </Form.Item>
      </Form>
    </Modal>
  )
}
