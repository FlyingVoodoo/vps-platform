"""Issue #7: run in an external venv with openapi-spec-validator installed.
No runtime or project dependencies are added. See issue-7-validation.md.
"""
from pathlib import Path
import re
import yaml
from openapi_spec_validator import validate_spec
from openapi_schema_validator import OAS30Validator

ROOT = Path(__file__).resolve().parents[2]

class UniqueLoader(yaml.SafeLoader):
    pass

def mapping(loader, node, deep=False):
    result = {}
    for key_node, value_node in node.value:
        key = loader.construct_object(key_node, deep=deep)
        if key in result:
            raise AssertionError(f'Duplicate YAML key: {key}')
        result[key] = loader.construct_object(value_node, deep=deep)
    return result

UniqueLoader.add_constructor(yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG, mapping)
spec = yaml.load((ROOT / 'docs/openapi.yaml').read_text(), Loader=UniqueLoader)
validate_spec(spec)
refs = 0
examples = 0

def resolve(value):
    global refs
    if isinstance(value, dict):
        if '$ref' in value:
            refs += 1
            pointer = value['$ref']
            assert pointer.startswith('#/'), pointer
            target = spec
            for key in pointer[2:].split('/'):
                target = target[key.replace('~1', '/').replace('~0', '~')]
            return resolve(target)
        return {k: resolve(v) for k, v in value.items()}
    if isinstance(value, list):
        return [resolve(v) for v in value]
    return value

expanded = resolve(spec)

def check_examples(node):
    global examples
    if isinstance(node, dict):
        if 'example' in node:
            schema = node.get('schema')
            if schema is None and 'type' in node:
                schema = {k: v for k, v in node.items() if k != 'example'}
            if schema:
                OAS30Validator(schema, format_checker=OAS30Validator.FORMAT_CHECKER).validate(node['example'])
                examples += 1
        for value in node.values():
            check_examples(value)
    elif isinstance(node, list):
        for value in node:
            check_examples(value)

check_examples(expanded)
expected = {('/healthz', 'get'), ('/readyz', 'get'), ('/api/v1/auth/login', 'post')}
for entity in ('users', 'regions', 'nodes', 'plans', 'prices'):
    expected |= {(f'/api/v1/{entity}', m) for m in ('get', 'post')}
    expected |= {(f'/api/v1/{entity}/{{id}}', m) for m in ('get', 'patch', 'delete')}
expected |= {('/api/v1/instances', m) for m in ('get', 'post')}
expected |= {('/api/v1/instances/{id}', m) for m in ('get', 'patch')}
expected |= {(f'/api/v1/instances/{{id}}/{a}', 'post') for a in ('extend', 'terminate')}
expected |= {(p, 'get') for p in ('/api/v1/wallet', '/api/v1/wallet/transactions', '/api/v1/instances/{id}/invoices')}
expected.add(('/api/v1/users/{id}/topup', 'post'))
reports = ('active-rentals', 'utilization', 'revenue', 'popular-plans', 'inactive-users', 'expiring-rentals', 'user-spend', 'price-history')
expected |= {(f'/api/v1/reports/{r}', 'get') for r in reports}
expected |= {(f'/api/v1/admin/maintenance/{p}', 'post') for p in ('revenue/refresh', 'rentals/expire')}
actual = set()
operation_ids = set()
collections = 0
for path, item in expanded['paths'].items():
    for method, operation in item.items():
        if method == 'parameters':
            continue
        actual.add((path, method))
        oid = operation['operationId']
        assert oid not in operation_ids, oid
        operation_ids.add(oid)
        assert operation['summary'] and operation['description'] and operation['x-permissions']
        params = item.get('parameters', []) + operation.get('parameters', [])
        path_params = {p['name'] for p in params if p['in'] == 'path' and p['required']}
        assert path_params == set(re.findall(r'\{([^}]+)\}', path)), path
        public = path in ('/healthz', '/readyz', '/api/v1/auth/login')
        assert operation['security'] == ([] if public else [{'bearerAuth': []}]), oid
        if not public:
            assert {'401', '403'} <= operation['responses'].keys(), oid
        for response in operation['responses'].values():
            for media in response.get('content', {}).values():
                assert 'example' in media, oid
                assert 'password_hash' not in str(media['schema']), oid
        if method == 'get':
            media = operation['responses']['200'].get('content', {}).get('application/json', {})
            props = media.get('schema', {}).get('properties', {})
            if 'items' in props:
                collections += 1
                assert set(props) == {'items', 'total', 'limit', 'offset'}, oid
                query = {p['name']: p['schema'] for p in params if p['in'] == 'query'}
                assert query['limit']['minimum'] == 1 and query['limit']['maximum'] == 100
                assert query['limit']['default'] == 20 and query['offset']['minimum'] == 0
                assert query['sort']['default'] in query['sort']['enum']
        if oid in ('instances_rent', 'instances_extend', 'wallet_topup'):
            assert any(p['name'] == 'Idempotency-Key' and p['required'] and p['schema']['format'] == 'uuid' for p in params)
assert actual == expected, (expected - actual, actual - expected)
assert collections == 16, collections
print(f'PASS: OpenAPI 3.0.3; duplicate YAML keys; {len(actual)} operations; {refs} resolved ref occurrences; {examples} schema/media examples; path parameters, security, coverage, {collections} collection contracts.')
