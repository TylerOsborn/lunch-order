UPDATE donation_requests 
SET status = 'fulfilled', donation_id = ?, updated_at = NOW() 
WHERE id = ? AND status = 'pending';