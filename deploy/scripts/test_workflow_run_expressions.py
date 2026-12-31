"""GitHub Actions rejects a workflow whose run block is a template over 21000 chars.

A run: scalar that contains any ${{ }} is evaluated as an expression template,
and the template has a hard 21000-character limit. A larger block that stays
free of ${{ }} is fine; a block of any size that uses one is not. This guards
the workflows against reintroducing an inline expression into such a block.
"""
import re
import unittest
from pathlib import Path

MAX_TEMPLATE_LENGTH = 21000
RUN_BLOCK = re.compile(r'^(?P<indent>\s*)run:\s*(?P<style>\|[-+]?)\s*$')
EXPRESSION = '${{'


def literal_run_blocks(text):
    """Yield (start_line, body) for every run: | literal block in text."""
    lines = text.splitlines(keepends=True)
    index = 0
    while index < len(lines):
        match = RUN_BLOCK.match(lines[index].rstrip('\r\n'))
        if not match:
            index += 1
            continue
        key_indent = len(match.group('indent'))
        start = index + 1
        body = []
        index += 1
        while index < len(lines):
            line = lines[index]
            if line.strip() == '':
                body.append(line)
                index += 1
                continue
            indent = len(line) - len(line.lstrip(' '))
            if indent <= key_indent:
                break
            body.append(line)
            index += 1
        while body and body[-1].strip() == '':
            body.pop()
        yield start + 1, ''.join(body)


def oversized_expressions(root):
    """Return (path, line, length) for every run block that breaks the limit."""
    hits = []
    for path in sorted((root / '.github' / 'workflows').glob('*.yml')):
        for start_line, body in literal_run_blocks(path.read_text()):
            if EXPRESSION in body and len(body) > MAX_TEMPLATE_LENGTH:
                hits.append((path, start_line, len(body)))
    return hits


class WorkflowRunExpressionLengthTest(unittest.TestCase):
    def test_no_run_block_exceeds_expression_template_length(self):
        root = Path(__file__).resolve().parents[2]
        hits = oversized_expressions(root)
        self.assertEqual(
            [],
            [
                f'{path.relative_to(root)}:{line} run block is {length} chars '
                f'and contains {EXPRESSION}'
                for path, line, length in hits
            ],
        )


if __name__ == '__main__':
    unittest.main()
