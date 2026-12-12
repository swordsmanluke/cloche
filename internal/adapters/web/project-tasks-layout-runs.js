// The Recent rows served to project-tasks-layout.test.js as GET /api/recent-runs:
// a long unbroken title, a long workflow name and failed rows, so the narrow
// layout is measured with realistic data. Also read by features/.
'use strict';

const LONG_TITLE = 'Supercalifragilisticexpialidocious' + 'LongUnbrokenTaskTitleWithNoSpacesAtAll'.repeat(4);
const run = (i, o) => Object.assign({
    id: 'cloche-r' + i, runId: 'run-' + i, title: 'Layout check task ' + i, project: 'cloche', projectSlug: 'cloche',
    workflow: 'develop', outcome: 'passed', note: '', attempts: 1, durationSec: 600 + i * 90, tokens: 12000 * i,
    finishedAt: new Date(Date.now() - (i + 1) * 3600000).toISOString(),
}, o);
const RUNS = [
    run(0, { title: LONG_TITLE, id: 'cloche-' + 'x'.repeat(60) }),
    run(1, { workflow: 'a-very-long-workflow-name-' + 'segment-'.repeat(8), title: 'Long workflow name' }),
    run(2, { outcome: 'failed', note: 'at develop > test, on every attempt, with the same error', attempts: 3, title: 'Failed with a long note' }),
    run(3, { outcome: 'failed', title: LONG_TITLE + ' failed', note: 'at develop > implement' }),
    run(4), run(5), run(6),
];

module.exports = { RUNS };
