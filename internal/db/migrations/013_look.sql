-- New stages are slate, and stages that still have the first standard colours get the new ones.
ALTER TABLE stages ALTER COLUMN color SET DEFAULT '#64748b';
UPDATE stages SET color = CASE color WHEN '#5b7f95' THEN '#7b8fb8' WHEN '#3f8f86' THEN '#4d7ee0' WHEN '#b07d2b' THEN '#8b6bd6' WHEN '#3c8a4e' THEN '#1d4ed8' WHEN '#a4574c' THEN '#94a3b8' WHEN '#6b7f7a' THEN '#64748b' ELSE color END;
-- An order needs a script before it can be called.
INSERT INTO robocall_templates(company_id,name,lang,greeting,keys,is_default)
SELECT c.id,'Standard script','en','Hello {{customer_name}}. This is {{store}}. You ordered {{items}} for {{amount}} {{currency}}. Press 1 to confirm your order. Press 2 to cancel it. Press 9 to hear this again.','[{"key":"1","action":"confirm"},{"key":"2","action":"cancel"},{"key":"9","action":"repeat"}]',true
FROM companies c WHERE NOT EXISTS (SELECT 1 FROM robocall_templates t WHERE t.company_id=c.id);
