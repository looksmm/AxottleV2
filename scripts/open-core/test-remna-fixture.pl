# Loopback fixture for test-embedded.py in the disposable postgres:17 container.
use strict;
use IO::Socket::INET;
my $listener = IO::Socket::INET->new(LocalAddr=>'127.0.0.1',LocalPort=>19865,Listen=>8,ReuseAddr=>1) or die;
my %response=('/api/internal-squads'=>'{"internalSquads":[]}', '/api/config-profiles'=>'{"configProfiles":[]}', '/api/nodes'=>'[]','/api/users'=>'{"users":[],"total":0}');
while (my $c=$listener->accept()) {
    my $request=<$c> // '';
    my ($path)=$request =~ /^GET ([^? ]+)/;
    my $ok=0;
    while (my $h=<$c>) {
        last if $h =~ /^\r?$/;
        $ok=1 if $h =~ /^Authorization: Bearer \Q$ENV{AXO_FIXTURE}\E\r?$/i;
    }
    my $status=$ok && defined $response{$path} ? '200 OK' : '403 Forbidden';
    my $body='{"response":'.($response{$path}//'null').'}';
    print $c "HTTP/1.1 $status\r\nContent-Type: application/json\r\nConnection: close\r\nContent-Length: ",length($body),"\r\n\r\n",$body;
    close $c;
}
