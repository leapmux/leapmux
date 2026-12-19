import { expectRunningChildCompletes, HELD_NATIVE_CHILD_DESCRIPTION } from '../helpers/runningChildProof'
import { qoderTest } from '../qoder-fixtures'
import { runningChild } from './scenarios'

// Qoder 1.1.111 runs a child in the background unless its spawn call states otherwise. It drops the ended child from
// background_tasks_changed before task_updated and task_notification report the status, so the row must still end
// with the reported status.
qoderTest('follows a native child from running to completed in the Background tasks sidebar', async ({ native }) => {
  await expectRunningChildCompletes(await runningChild(native, { background: true }), { rowText: HELD_NATIVE_CHILD_DESCRIPTION })
})
