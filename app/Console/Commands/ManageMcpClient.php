<?php

namespace App\Console\Commands;

use Illuminate\Console\Command;

class ManageMcpClient extends Command
{
    /**
     * The name and signature of the console command.
     *
     * @var string
     */
    protected $signature = 'mcp:client {action : add, rotate, or revoke} {name : Unique client name}';

    /**
     * The console command description.
     *
     * @var string
     */
    protected $description = 'Add, rotate, or revoke one allowlisted MCP client credential.';

    /**
     * Execute the console command.
     */
    public function handle(): int
    {
        $action = $this->argument('action');
        $name = $this->argument('name');
        if (!in_array($action, ['add', 'rotate', 'revoke'], true) || !preg_match('/^[A-Za-z0-9._-]{1,80}$/', $name)) {
            $this->error('Invalid action or client name.');
            return self::FAILURE;
        }

        $client = \Illuminate\Support\Facades\DB::table('mcp_clients')->where('name', $name)->first();
        if ($action === 'revoke') {
            if (!$client) { $this->error('Client not found.'); return self::FAILURE; }
            \Illuminate\Support\Facades\DB::table('mcp_clients')->where('id', $client->id)->update(['active' => false, 'updated_at' => now()]);
            $this->info('Client revoked.');
            return self::SUCCESS;
        }
        if (($action === 'add' && $client) || ($action === 'rotate' && !$client)) {
            $this->error($action === 'add' ? 'Client already exists.' : 'Client not found.');
            return self::FAILURE;
        }

        $token = rtrim(strtr(base64_encode(random_bytes(32)), '+/', '-_'), '=');
        $data = ['token_hash' => hash('sha256', $token), 'active' => true, 'expires_at' => now()->addDays(90), 'updated_at' => now()];
        if ($client) {
            \Illuminate\Support\Facades\DB::table('mcp_clients')->where('id', $client->id)->update($data);
        } else {
            $data += ['name' => $name, 'created_at' => now()];
            \Illuminate\Support\Facades\DB::table('mcp_clients')->insert($data);
        }

        $this->warn('Copy this client token now; it will not be shown again:');
        $this->line($token);
        return self::SUCCESS;
    }
}
