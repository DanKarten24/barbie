#!/usr/bin/env python3
"""Fix emoji and parentheses outside YAML quotes in conversation-ux-layer-spec.yaml"""
import re

with open('specs/core/conversation-ux-layer-spec.yaml', 'r') as f:
    content = f.read()

lines = content.split('\n')
fixed_lines = []

for i, line in enumerate(lines):
    # Skip block scalars continuation lines
    if i > 0 and lines[i-1].strip().endswith('|'):
        fixed_lines.append(line)
        continue
    
    has_check = '\u2705' in line
    has_cross = '\u274C' in line
    has_arrow = '\u2192' in line
    has_paren = '(' in line and ')' in line
    
    # Pattern: value: "text" EMOJI
    if (has_check or has_cross) and not has_paren:
        m = re.match(r'^(\s*(?:- )?(?:example|preferred|good|bad|correct|prohibited|handling|rendering):\s*)(".*?")\s*[\u2705\u274C]$', line)
        if m:
            emoji = '\u2705' if '\u2705' in line else '\u274C'
            fixed_lines.append(m.group(1) + "'" + m.group(2) + " " + emoji + "'")
            continue
    
    # Pattern: value: text EMOJI (unquoted)
    if (has_check or has_cross) and not has_paren:
        m = re.match(r'^(\s*(?:- )?(?:example|preferred|good|bad|correct|prohibited|handling|rendering):\s*)([^"\'].*?)\s*[\u2705\u274C]$', line)
        if m:
            emoji = '\u2705' if '\u2705' in line else '\u274C'
            fixed_lines.append(m.group(1) + "'" + m.group(2).strip() + " " + emoji + "'")
            continue
    
    # Pattern: "text" (something) with or without emoji
    if has_paren:
        m = re.match(r'^(\s*(?:- )?)(".*?")\s*(\(.*?\))\s*[\u2705\u274C]?\s*$', line)
        if m:
            suffix = ''
            if '\u2705' in line:
                suffix = ' \u2705'
            elif '\u274C' in line:
                suffix = ' \u274C'
            fixed_lines.append(m.group(1) + "'" + m.group(2) + "' " + m.group(3) + suffix)
            continue
    
    # Pattern: "text" ARROW something
    if has_arrow:
        m = re.match(r'^(\s*(?:- )?(?:example|preferred|good|bad|correct|prohibited|handling|rendering):\s*)(".*?")\s*\u2192\s*(.*)$', line)
        if m:
            fixed_lines.append(m.group(1) + "'" + m.group(2) + " \u2192 " + m.group(3) + "'")
            continue
    
    # Pattern: Bot/System: "text" EMOJI
    if has_check or has_cross:
        m = re.match(r'^(\s*)(Bot|System):\s*(".*?")\s*[\u2705\u274C]$', line)
        if m:
            emoji = '\u2705' if '\u2705' in line else '\u274C'
            fixed_lines.append(m.group(1) + m.group(2) + ': ' + m.group(3) + " " + emoji)
            continue
    
    fixed_lines.append(line)

result = '\n'.join(fixed_lines)
with open('specs/core/conversation-ux-layer-spec.yaml', 'w') as f:
    f.write(result)

print('Done - fixed YAML emoji/parentheses issues')