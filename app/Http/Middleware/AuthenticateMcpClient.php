<?php

namespace App\Http\Middleware;

use Closure;
use Illuminate\Cache\RateLimiter;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Log;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\HttpFoundation\IpUtils;

class AuthenticateMcpClient
{
    public function handle(Request $request, Closure $next): Response
    {
        if (!config('mcp.enabled', false) || !config('database.connections.mcp_readonly.username') || !config('database.connections.mcp_readonly.password')) {
            return response()->json(['error' => 'Not Found'], 404);
        }
        $allowedIps = config('mcp.allowed_ips', []);
        if ($allowedIps !== [] && !IpUtils::checkIp($request->ip(), $allowedIps)) {
            Log::notice('MCP request rejected by IP allowlist', ['ip' => $request->ip()]);
            return response()->json(['error' => 'Unauthorized'], 401);
        }

        $token = $request->bearerToken();
        if (!$token || strlen($token) > 256) {
            return response()->json(['error' => 'Unauthorized'], 401);
        }

        $client = DB::connection('mcp_readonly')->table('mcp_clients')
            ->where('token_hash', hash('sha256', $token))
            ->where('active', true)
            ->first();

        if (!$client || !hash_equals($client->token_hash, hash('sha256', $token)) || now()->greaterThanOrEqualTo($client->expires_at)) {
            Log::notice('MCP client authentication rejected', ['ip' => $request->ip()]);
            return response()->json(['error' => 'Unauthorized'], 401);
        }
        $clientIps = array_filter(array_map('trim', explode(',', $client->allowed_ips ?? '')));
        if ($clientIps !== [] && !IpUtils::checkIp($request->ip(), $clientIps)) {
            Log::notice('MCP client IP rejected', ['client_id' => $client->id, 'ip' => $request->ip()]);
            return response()->json(['error' => 'Unauthorized'], 401);
        }

        $request->attributes->set('mcp_client_id', $client->id);
        $limiter = app(RateLimiter::class);
        $key = 'mcp-client:'.$client->id;
        if ($limiter->tooManyAttempts($key, (int) config('mcp.rate_limit', 60))) {
            Log::notice('MCP request rate limited', ['client_id' => $client->id]);
            return response()->json(['error' => 'Too Many Requests'], 429);
        }
        $limiter->hit($key, 60);

        $response = $next($request);
        $payload = $request->json()->all();
        Log::info('MCP request', [
            'client_id' => $client->id,
            'method' => $payload['method'] ?? 'unknown',
            'tool' => $payload['params']['name'] ?? null,
            'status' => $response->getStatusCode(),
        ]);

        return $response;
    }
}
