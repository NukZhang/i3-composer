import test from 'node:test';
import assert from 'node:assert/strict';
import { pbcTestSource } from '../src/derive.js';

test('pbcTestSource 识别 Java backend/pom.xml、根 pom.xml 及多栈手工测试文件', () => {
  const head = { no: '1.0.2', tree: { code: '1.0.2' } };

  assert.equal(
    pbcTestSource(
      head,
      { commit: '1.0.2', total: 3, sandbox: 'jdk21-maven-offline' },
      { code: [{ v: '1.0.2', st: 'accepted', source: '生成', files: { 'backend/pom.xml': '<project/>' } }] },
      false,
    ),
    'Java Spring Boot 3 (JUnit 5) + Vue 3 离线测试',
  );

  assert.equal(
    pbcTestSource(
      head,
      { commit: '1.0.2', total: 2, sandbox: 'jdk21-maven-offline' },
      { code: [{ v: '1.0.2', st: 'accepted', source: '生成', files: { 'pom.xml': '<project/>' } }] },
      false,
    ),
    'Java Spring Boot 3 (JUnit 5) + Vue 3 离线测试',
  );

  assert.equal(
    pbcTestSource(
      head,
      { commit: '1.0.2', total: 2 },
      {
        code: [{
          v: '1.0.2',
          st: 'accepted',
          source: '手动编辑',
          files: {
            'backend/pom.xml': '<project/>',
            'backend/src/test/java/pbc/OrderTest.java': 'class OrderTest {}',
          },
        }],
      },
      false,
    ),
    '当前提交的业务测试',
  );
});
